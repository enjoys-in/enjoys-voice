import { execFile } from 'node:child_process';
import { FailureLimiter, type FailureStore } from '@/core/failure-limiter';

export interface SipAbuseGuardOptions {
  /** Offenses within `windowMs` before an IP is banned. */
  threshold: number;
  /** How long (ms) an offense is remembered after the latest one. */
  windowMs: number;
  /** How long (ms) a ban lasts. */
  banMs: number;
  /** Optional OS firewall command run on ban. `{ip}` is replaced with the
   *  offending address. Empty string disables the kernel-level ban. */
  firewallCmd?: string;
  /** Sources that must never be penalized (trunk edges, office IPs). */
  isTrusted?: (ip: string) => boolean;
  /** Where offense counts and bans live; in-memory unless given (e.g. Redis, shared by all servers). */
  store?: FailureStore;
}

/** Strict IPv4 / IPv6 literal check — defense-in-depth before an IP is ever
 *  handed to a firewall command (we use execFile, so there is no shell to
 *  inject into, but a malformed value should still never be acted on). */
function isValidIp(ip: string): boolean {
  if (/^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.test(ip)) {
    return ip.split('.').every((o) => Number(o) <= 255);
  }
  // Compact IPv6 validity (hex groups + optional `::`), good enough to gate a
  // firewall call without pulling in a dependency.
  return /^[0-9a-fA-F:]+$/.test(ip) && ip.includes(':') && ip.length <= 45;
}

/**
 * SIP abuse tracker / soft-firewall. Counts misbehavior per source IP (flood,
 * credential scanning, toll-fraud / spoofed INVITEs) and bans repeat
 * offenders. A banned IP is refused at the very top of the REGISTER/INVITE
 * handlers — before any rate accounting, routing, DB lookup, or call-history
 * write — so scanners are cheap to reject and never pollute call logs. With a
 * Redis store every server sees the same counts and bans.
 *
 * When `firewallCmd` is configured the ban is ALSO pushed to the OS firewall
 * (e.g. `ipset add callnet-ban {ip} -exist`) so future packets can be dropped
 * in the kernel and "never hit the app" at all. The command is run via
 * `execFile` (no shell) with the validated IP as a discrete argument, so it is
 * not vulnerable to command injection.
 */
export class SipAbuseGuard {
  private readonly limiter: FailureLimiter;
  private readonly firewallCmd: string;
  private readonly isTrusted: (ip: string) => boolean;

  constructor(opts: SipAbuseGuardOptions) {
    const banMs = Math.max(1000, opts.banMs);
    this.limiter = new FailureLimiter(
      { maxFailures: Math.max(1, opts.threshold), windowMs: Math.max(1000, opts.windowMs), lockoutMs: banMs },
      opts.store,
    );
    this.firewallCmd = (opts.firewallCmd || '').trim();
    this.isTrusted = opts.isTrusted ?? (() => false);
  }

  /** True while `ip` is actively banned. */
  isBanned(ip: string): Promise<boolean> {
    return this.limiter.isLocked(ip);
  }

  /** Record one offense for `ip`; bans it once the threshold is crossed. */
  async recordOffense(ip: string, reason: string): Promise<void> {
    if (!ip || this.isTrusted(ip)) return; // never penalize trusted sources
    if (!(await this.limiter.fail(ip))) return;
    console.warn(`⛔ SIP abuse: banning ${ip} (last offense: ${reason})`);
    this.applyFirewall(ip);
  }

  /** A legitimate, authenticated action (e.g. a successful REGISTER) clears the
   *  offense tally for `ip` — but NOT an active ban — so real users sharing a
   *  NAT with a scanner aren't penalized for its behavior. */
  recordSuccess(ip: string): Promise<void> {
    return this.limiter.succeed(ip);
  }

  private applyFirewall(ip: string): void {
    if (!this.firewallCmd) return;
    if (!isValidIp(ip)) {
      console.warn(`SIP abuse: refusing firewall ban for malformed IP "${ip}"`);
      return;
    }
    // Split on whitespace and substitute the {ip} placeholder. execFile runs the
    // binary directly (no shell), so each token is a literal argv entry.
    const parts = this.firewallCmd.split(/\s+/).map((p) => (p === '{ip}' ? ip : p));
    const [cmd, ...args] = parts;
    if (!cmd) return;
    execFile(cmd, args, (err) => {
      if (err) console.warn(`SIP abuse: firewall command failed for ${ip}: ${err.message}`);
      else console.log(`⛔ SIP abuse: firewall ban applied for ${ip}`);
    });
  }
}
