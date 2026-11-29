"use client";

import { useState } from "react";
import {
  PhoneIncoming,
  ListTree,
  PhoneForwarded,
  Bot,
  ShieldCheck,
  Radio,
  Sparkles,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { BrandMark } from "../BrandMark";
import { FormField, SegmentedTabs, StatusBadge } from "../ui/saas-kit";
import { useAuthStore } from "../../stores";
import { goApi, GoApiError } from "../../lib/go-api";
import { loginSchema } from "../../lib/validations";
import { useBranding } from "../../hooks/useBranding";

type Mode = "password" | "otp" | "signup";
type AuthResult = Awaited<ReturnType<typeof goApi.auth.login>>;

const PREVIEW_BRANCHES = [
  { key: "1", label: "Sales & Billing", target: "Queue · 1001" },
  { key: "2", label: "Technical Support", target: "AI Concierge" },
  { key: "0", label: "Live Operator", target: "Ring Group" },
];

export function LoginScreen() {
  const [mode, setMode] = useState<Mode>("password");
  const [extension, setExtension] = useState("");
  const [password, setPassword] = useState("");
  const [name, setName] = useState("");
  const [mobile, setMobile] = useState("");
  const [code, setCode] = useState("");
  const [otpSent, setOtpSent] = useState(false);
  const [loading, setLoading] = useState(false);
  const [info, setInfo] = useState("");
  const [error, setError] = useState("");
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({});
  const { brandName, tagline, logoUrl } = useBranding();
  const { login } = useAuthStore();

  const switchMode = (m: Mode) => {
    setMode(m);
    setError("");
    setInfo("");
    setFieldErrors({});
    setOtpSent(false);
    setCode("");
  };

  const applyAuth = (data: AuthResult) => {
    login(
      {
        extension: data.user.extension,
        username: data.user.username,
        name: data.user.name,
        mobile: data.user.mobile,
        isAdmin: data.user.isAdmin,
      },
      data.token,
      data.refreshToken,
      {
        wsUrl: data.sipConfig.wsUrl,
        sipWsUrl: data.sipConfig.sipWsUrl,
        domain: data.sipConfig.domain,
      },
    );
  };

  const fail = (err: unknown) => {
    setError(err instanceof GoApiError ? err.message : "Connection failed");
  };

  const handlePasswordLogin = async (e: React.FormEvent) => {
    e.preventDefault();
    setError("");
    setFieldErrors({});
    const result = loginSchema.safeParse({ username: extension, password });
    if (!result.success) {
      const errs: Record<string, string> = {};
      for (const issue of result.error.issues) {
        errs[issue.path[0] as string] = issue.message;
      }
      setFieldErrors(errs);
      return;
    }
    setLoading(true);
    try {
      applyAuth(await goApi.auth.login(extension, password));
    } catch (err) {
      fail(err);
    } finally {
      setLoading(false);
    }
  };

  const requestCode = async (purpose: "login" | "signup") => {
    setError("");
    setInfo("");
    if (!mobile.trim()) {
      setFieldErrors({ mobile: "Mobile number is required" });
      return;
    }
    if (purpose === "signup") {
      if (!name.trim()) {
        setFieldErrors({ name: "Name is required" });
        return;
      }
      if (password.length < 4) {
        setFieldErrors({ password: "Password must be at least 4 characters" });
        return;
      }
    }
    setFieldErrors({});
    setLoading(true);
    try {
      await goApi.auth.requestOtp(mobile.trim(), purpose);
      setOtpSent(true);
      setInfo("We sent a verification code to your phone.");
    } catch (err) {
      fail(err);
    } finally {
      setLoading(false);
    }
  };

  const verifyCode = async (purpose: "login" | "signup") => {
    setError("");
    if (code.trim().length < 4) {
      setFieldErrors({ code: "Enter the code from the SMS" });
      return;
    }
    setFieldErrors({});
    setLoading(true);
    try {
      const data =
        purpose === "login"
          ? await goApi.auth.loginOtp(mobile.trim(), code.trim())
          : await goApi.auth.signupVerify(name.trim(), mobile.trim(), password, code.trim());
      applyAuth(data);
    } catch (err) {
      fail(err);
    } finally {
      setLoading(false);
    }
  };

  const submitOtpOrSignup = (e: React.FormEvent, purpose: "login" | "signup") => {
    e.preventDefault();
    if (otpSent) void verifyCode(purpose);
    else void requestCode(purpose);
  };

  return (
    <div className="relative grid min-h-dvh bg-background lg:grid-cols-2">
      {/* Left SaaS product showcase */}
      <div className="relative hidden flex-col justify-between overflow-hidden border-r border-border/60 bg-saas-grid p-10 lg:flex">
        <div className="pointer-events-none absolute -top-32 -left-32 h-96 w-96 rounded-full bg-primary/15 blur-3xl" />
        <div className="pointer-events-none absolute -right-24 -bottom-24 h-80 w-80 rounded-full bg-emerald-500/10 blur-3xl" />

        <div className="relative flex items-center gap-3">
          {logoUrl ? (
            // eslint-disable-next-line @next/next/no-img-element
            <img src={logoUrl} alt={brandName} className="h-9 w-9 rounded-xl object-contain" />
          ) : (
            <BrandMark className="h-9 w-9 rounded-xl shadow-md" />
          )}
          <div>
            <p className="text-base font-semibold tracking-tight">{brandName}</p>
            <p className="text-xs text-muted-foreground">{tagline || "Cloud VoIP & IVR Studio"}</p>
          </div>
        </div>

        <div className="relative my-auto max-w-lg space-y-7">
          <div className="space-y-3">
            <StatusBadge label="WebRTC + Visual IVR Platform" tone="info" dot />
            <h1 className="text-3xl font-semibold tracking-tight text-foreground xl:text-4xl">
              Design intelligent IVR call menus in minutes.
            </h1>
            <p className="text-sm leading-relaxed text-muted-foreground">
              Build multi-level DTMF menus, route inbound DIDs, connect AI voice agents, and take crystal-clear browser calls from one workspace.
            </p>
          </div>

          {/* Interactive-style visual IVR preview card */}
          <div className="rounded-2xl border border-border/70 bg-card/85 p-4 shadow-xl backdrop-blur-md">
            <div className="flex items-center justify-between border-b border-border/50 pb-3">
              <div className="flex items-center gap-2 text-xs font-medium">
                <PhoneIncoming className="h-4 w-4 text-emerald-500" />
                <span>Main Reception IVR</span>
                <span className="rounded bg-muted px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground">
                  ext. 5000
                </span>
              </div>
              <StatusBadge label="Live" tone="success" dot pulse />
            </div>
            <div className="mt-3 space-y-2">
              <div className="flex items-center gap-2 rounded-lg border border-sky-500/25 bg-sky-500/10 px-3 py-2 text-xs">
                <ListTree className="h-3.5 w-3.5 text-sky-500" />
                <span className="truncate font-medium">
                  “Thanks for calling. Press 1 for Sales, 2 for Support…”
                </span>
              </div>
              <div className="grid gap-1.5 pl-4">
                {PREVIEW_BRANCHES.map((b) => (
                  <div
                    key={b.key}
                    className="flex items-center justify-between rounded-lg border border-border/50 bg-background/60 px-2.5 py-1.5 text-xs"
                  >
                    <div className="flex items-center gap-2">
                      <span className="flex h-5 w-5 items-center justify-center rounded bg-primary/15 font-mono text-[11px] font-semibold text-primary">
                        {b.key}
                      </span>
                      <span className="font-medium">{b.label}</span>
                    </div>
                    <span className="flex items-center gap-1 text-[11px] text-muted-foreground">
                      {b.key === "2" ? <Bot className="h-3 w-3 text-cyan-500" /> : <PhoneForwarded className="h-3 w-3 text-amber-500" />}
                      {b.target}
                    </span>
                  </div>
                ))}
              </div>
            </div>
          </div>

          <div className="grid grid-cols-3 gap-3 text-xs text-muted-foreground">
            <div className="flex items-center gap-2 rounded-xl border border-border/50 bg-card/40 px-3 py-2">
              <Radio className="h-4 w-4 shrink-0 text-emerald-500" />
              <span>HD WebRTC</span>
            </div>
            <div className="flex items-center gap-2 rounded-xl border border-border/50 bg-card/40 px-3 py-2">
              <Sparkles className="h-4 w-4 shrink-0 text-primary" />
              <span>Visual Flows</span>
            </div>
            <div className="flex items-center gap-2 rounded-xl border border-border/50 bg-card/40 px-3 py-2">
              <ShieldCheck className="h-4 w-4 shrink-0 text-sky-500" />
              <span>SIP Secured</span>
            </div>
          </div>
        </div>

        <p className="relative text-xs text-muted-foreground">
          Self-service IVR builder · Real-time DTMF routing · Browser softphone
        </p>
      </div>

      {/* Right auth column */}
      <div className="flex items-center justify-center p-6 sm:p-10">
        <Card className="w-full max-w-sm border-border/60 bg-card/80 shadow-lg backdrop-blur-md">
          <CardHeader className="space-y-2 text-center">
            <div className="mx-auto flex h-11 w-11 items-center justify-center lg:hidden">
              {logoUrl ? (
                // eslint-disable-next-line @next/next/no-img-element
                <img src={logoUrl} alt={brandName} className="h-11 w-11 rounded-xl object-contain" />
              ) : (
                <BrandMark className="h-11 w-11 rounded-xl" />
              )}
            </div>
            <CardTitle className="text-xl font-semibold tracking-tight">
              {mode === "signup" ? "Create your workspace" : `Sign in to ${brandName}`}
            </CardTitle>
            <CardDescription className="text-xs">
              {mode === "signup"
                ? "Provision your extension and launch IVR flows"
                : mode === "otp"
                  ? "Receive a one-time SMS login code"
                  : "Enter your extension or mobile number"}
            </CardDescription>
          </CardHeader>

          <CardContent className="space-y-4">
            <SegmentedTabs
              value={mode}
              onChange={switchMode}
              className="grid w-full grid-cols-3"
              options={[
                { value: "password", label: "Password" },
                { value: "otp", label: "OTP" },
                { value: "signup", label: "Sign up" },
              ]}
            />

            {mode === "password" && (
              <form onSubmit={handlePasswordLogin} className="space-y-3.5">
                <FormField label="Extension / Phone" error={fieldErrors.username}>
                  <Input
                    placeholder="1001 or 9876543210"
                    value={extension}
                    onChange={(e) => setExtension(e.target.value)}
                    autoComplete="username"
                  />
                </FormField>
                <FormField label="Password" error={fieldErrors.password}>
                  <Input
                    type="password"
                    placeholder="••••••••"
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    autoComplete="current-password"
                  />
                </FormField>
                {error && <p className="text-xs text-destructive">{error}</p>}
                <Button type="submit" className="w-full" disabled={loading}>
                  {loading ? "Connecting…" : "Sign in"}
                </Button>
              </form>
            )}

            {mode === "otp" && (
              <form onSubmit={(e) => submitOtpOrSignup(e, "login")} className="space-y-3.5">
                <FormField label="Mobile number" error={fieldErrors.mobile}>
                  <Input
                    placeholder="9876543210"
                    value={mobile}
                    onChange={(e) => setMobile(e.target.value)}
                    disabled={otpSent}
                    autoComplete="tel"
                  />
                </FormField>
                {otpSent && (
                  <FormField label="Verification code" error={fieldErrors.code}>
                    <Input
                      inputMode="numeric"
                      placeholder="6-digit code"
                      value={code}
                      onChange={(e) => setCode(e.target.value)}
                      autoComplete="one-time-code"
                    />
                  </FormField>
                )}
                {info && <p className="text-xs text-muted-foreground">{info}</p>}
                {error && <p className="text-xs text-destructive">{error}</p>}
                <Button type="submit" className="w-full" disabled={loading}>
                  {loading ? "Please wait…" : otpSent ? "Verify & sign in" : "Send code"}
                </Button>
                {otpSent && (
                  <button
                    type="button"
                    onClick={() => void requestCode("login")}
                    disabled={loading}
                    className="w-full text-xs text-muted-foreground hover:text-foreground"
                  >
                    Resend code
                  </button>
                )}
              </form>
            )}

            {mode === "signup" && (
              <form onSubmit={(e) => submitOtpOrSignup(e, "signup")} className="space-y-3.5">
                <FormField label="Full name" error={fieldErrors.name}>
                  <Input
                    placeholder="Alex Morgan"
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    disabled={otpSent}
                    autoComplete="name"
                  />
                </FormField>
                <FormField label="Mobile number" error={fieldErrors.mobile}>
                  <Input
                    placeholder="9876543210"
                    value={mobile}
                    onChange={(e) => setMobile(e.target.value)}
                    disabled={otpSent}
                    autoComplete="tel"
                  />
                </FormField>
                <FormField label="Password" error={fieldErrors.password}>
                  <Input
                    type="password"
                    placeholder="••••••••"
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    disabled={otpSent}
                    autoComplete="new-password"
                  />
                </FormField>
                {otpSent && (
                  <FormField label="Verification code" error={fieldErrors.code}>
                    <Input
                      inputMode="numeric"
                      placeholder="6-digit code"
                      value={code}
                      onChange={(e) => setCode(e.target.value)}
                      autoComplete="one-time-code"
                    />
                  </FormField>
                )}
                {info && <p className="text-xs text-muted-foreground">{info}</p>}
                {error && <p className="text-xs text-destructive">{error}</p>}
                <Button type="submit" className="w-full" disabled={loading}>
                  {loading ? "Please wait…" : otpSent ? "Create account" : "Send code"}
                </Button>
                {otpSent && (
                  <button
                    type="button"
                    onClick={() => void requestCode("signup")}
                    disabled={loading}
                    className="w-full text-xs text-muted-foreground hover:text-foreground"
                  >
                    Resend code
                  </button>
                )}
              </form>
            )}
          </CardContent>
        </Card>
      </div>
    </div>
  );
}
