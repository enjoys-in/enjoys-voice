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
import { BrandMark } from "../BrandMark";
import { ThemeToggle } from "../ui/ThemeToggle";
import { FormField, SegmentedTabs, StatusBadge } from "../ui/saas-kit";
import { PhoneInput } from "../ui/PhoneInput";
import { useAuthStore } from "../../stores";
import { goApi, GoApiError } from "../../lib/go-api";
import { loginSchema } from "../../lib/validations";
import { useBranding } from "../../hooks/useBranding";

type Mode = "password" | "otp" | "signup";
type Region = "india" | "other";
type AuthResult = Awaited<ReturnType<typeof goApi.auth.login>>;

// OTP is only offered to +91 mobiles.
const INDIAN_MOBILE = /^[6-9]\d{9}$/;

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
  const [region, setRegion] = useState<Region>("india");
  const [countryCode, setCountryCode] = useState("+1");
  const [code, setCode] = useState("");
  const [otpSent, setOtpSent] = useState(false);
  // Sign-up is WhatsApp OTP only; the password form opens when OTP fails.
  const [passwordSignup, setPasswordSignup] = useState(false);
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

  const switchRegion = (r: Region) => {
    setRegion(r);
    setMobile("");
    setError("");
    setInfo("");
    setFieldErrors({});
  };

  const fullMobile = () => (mode === "signup" && region === "other" ? countryCode : "+91") + mobile;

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
        password: data.sipConfig.password ?? data.user.extension,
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

  const signupFieldsValid = () => {
    if (!name.trim()) {
      setFieldErrors({ name: "Name is required" });
      return false;
    }
    if (passwordSignup && password.length < 4) {
      setFieldErrors({ password: "Password must be at least 4 characters" });
      return false;
    }
    return true;
  };

  // A failed OTP must not block sign-up: open the password form instead.
  // "Already registered" is not an OTP failure, so it only shows the message.
  const fallBackToPassword = (err: unknown) => {
    if (err instanceof GoApiError && err.status === 409) return;
    setPasswordSignup(true);
    setOtpSent(false);
    setCode("");
    setInfo("WhatsApp verification isn't available right now. Choose a password to sign up.");
  };

  const requestCode = async (purpose: "login" | "signup") => {
    setError("");
    setInfo("");
    if (!INDIAN_MOBILE.test(mobile)) {
      setFieldErrors({ mobile: "Enter a 10-digit Indian mobile number" });
      return;
    }
    if (purpose === "signup" && !signupFieldsValid()) return;
    setFieldErrors({});
    setLoading(true);
    try {
      await goApi.auth.requestOtp(fullMobile(), purpose);
      setOtpSent(true);
      setInfo("We sent a verification code to your WhatsApp (or SMS).");
    } catch (err) {
      fail(err);
      if (purpose === "signup") fallBackToPassword(err);
    } finally {
      setLoading(false);
    }
  };

  const verifyCode = async (purpose: "login" | "signup") => {
    setError("");
    if (code.trim().length < 4) {
      setFieldErrors({ code: "Enter the verification code" });
      return;
    }
    setFieldErrors({});
    setLoading(true);
    try {
      const data =
        purpose === "login"
          ? await goApi.auth.loginOtp(fullMobile(), code.trim())
          : await goApi.auth.signupVerify(name.trim(), fullMobile(), code.trim());
      applyAuth(data);
    } catch (err) {
      fail(err);
      // A wrong or expired code (400) can be retried; anything else falls back.
      if (purpose === "signup" && !(err instanceof GoApiError && err.status === 400)) fallBackToPassword(err);
    } finally {
      setLoading(false);
    }
  };

  const signupWithoutOtp = async () => {
    setError("");
    if (!signupFieldsValid()) return;
    if (region === "india" ? !INDIAN_MOBILE.test(mobile) : mobile.length < 6 || mobile.length > 14) {
      setFieldErrors({ mobile: "Enter a valid mobile number" });
      return;
    }
    setFieldErrors({});
    setLoading(true);
    try {
      applyAuth(await goApi.auth.signup(name.trim(), fullMobile(), password));
    } catch (err) {
      fail(err);
    } finally {
      setLoading(false);
    }
  };

  const submitOtpOrSignup = (e: React.FormEvent, purpose: "login" | "signup") => {
    e.preventDefault();
    if (purpose === "signup" && passwordSignup) void signupWithoutOtp();
    else if (otpSent) void verifyCode(purpose);
    else void requestCode(purpose);
  };

  const indianMobileInput = (
    <div className="flex gap-2">
      <span className="flex h-10 shrink-0 items-center rounded-lg border border-input bg-muted/50 px-3 text-sm">
        🇮🇳 +91
      </span>
      <Input
        className="h-10 flex-1"
        type="tel"
        inputMode="numeric"
        maxLength={10}
        placeholder="9876543210"
        value={mobile}
        onChange={(e) => setMobile(e.target.value.replace(/\D/g, "").slice(0, 10))}
        disabled={otpSent}
        autoComplete="tel-national"
      />
    </div>
  );

  const brandLogo = (size: string) =>
    logoUrl ? (
      // eslint-disable-next-line @next/next/no-img-element
      <img src={logoUrl} alt={brandName} className={`${size} rounded-lg object-contain`} />
    ) : (
      <BrandMark className={`${size} rounded-lg shadow-md shadow-primary/30`} />
    );

  const alertBox = (text: string, tone: "error" | "info") => (
    <p
      className={
        tone === "error"
          ? "rounded-lg border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive"
          : "rounded-lg border border-primary/25 bg-accent px-3 py-2 text-xs text-accent-foreground"
      }
    >
      {text}
    </p>
  );

  return (
    <div className="grid min-h-dvh bg-background lg:grid-cols-[1fr_1.05fr]">
      <aside className="relative hidden flex-col justify-between overflow-hidden border-r border-sidebar-border bg-sidebar p-12 lg:flex">
        <div className="pointer-events-none absolute inset-0 bg-grid [mask-image:linear-gradient(to_bottom,black,transparent)]" />
        <div className="pointer-events-none absolute -bottom-40 -left-24 h-96 w-96 rounded-full bg-primary/25 blur-3xl" />

        <div className="relative flex items-center gap-2.5">
          {brandLogo("h-8 w-8")}
          <div>
            <p className="text-[15px] font-semibold leading-none tracking-tight">{brandName}</p>
            <p className="mt-1 text-[11px] text-muted-foreground">{tagline || "Cloud VoIP & IVR Studio"}</p>
          </div>
        </div>

        <div className="relative my-auto max-w-md space-y-7">
          <div className="space-y-3">
            <StatusBadge label="WebRTC + Visual IVR Platform" tone="info" dot />
            <h1 className="text-3xl font-semibold tracking-tight">Design intelligent IVR call menus in minutes.</h1>
            <p className="text-sm leading-relaxed text-muted-foreground">
              Build multi-level DTMF menus, route inbound DIDs, connect AI voice agents, and take crystal-clear browser calls from one workspace.
            </p>
          </div>

          <div className="animate-fade-up rounded-2xl border border-border bg-card/90 p-4 shadow-2xl shadow-primary/10 backdrop-blur">
            <div className="flex items-center justify-between border-b border-border pb-3">
              <div className="flex items-center gap-2 text-xs font-medium">
                <PhoneIncoming className="h-4 w-4 text-success" />
                <span>Main Reception IVR</span>
                <span className="rounded bg-muted px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground">ext. 5000</span>
              </div>
              <StatusBadge label="Live" tone="success" dot pulse />
            </div>
            <div className="mt-3 space-y-2">
              <div className="flex items-center gap-2 rounded-lg border border-primary/25 bg-accent px-3 py-2 text-xs text-accent-foreground">
                <ListTree className="h-3.5 w-3.5" />
                <span className="truncate font-medium">“Thanks for calling. Press 1 for Sales, 2 for Support…”</span>
              </div>
              <div className="grid gap-1.5 pl-4">
                {PREVIEW_BRANCHES.map((b) => (
                  <div key={b.key} className="flex items-center justify-between rounded-lg border border-border bg-background px-2.5 py-1.5 text-xs">
                    <div className="flex items-center gap-2">
                      <span className="flex h-5 w-5 items-center justify-center rounded bg-primary/15 font-mono text-[11px] font-semibold text-primary">
                        {b.key}
                      </span>
                      <span className="font-medium">{b.label}</span>
                    </div>
                    <span className="flex items-center gap-1 text-[11px] text-muted-foreground">
                      {b.key === "2" ? <Bot className="h-3 w-3 text-primary" /> : <PhoneForwarded className="h-3 w-3 text-warning" />}
                      {b.target}
                    </span>
                  </div>
                ))}
              </div>
            </div>
          </div>

          <ul className="space-y-3">
            {[
              { icon: Radio, text: "HD WebRTC calling in the browser" },
              { icon: Sparkles, text: "Visual IVR flows with live routing" },
              { icon: ShieldCheck, text: "Secured SIP over TLS" },
            ].map((p) => (
              <li key={p.text} className="flex items-center gap-3 text-sm text-muted-foreground">
                <span className="flex h-8 w-8 items-center justify-center rounded-lg bg-accent text-accent-foreground">
                  <p.icon className="h-4 w-4" />
                </span>
                {p.text}
              </li>
            ))}
          </ul>
        </div>

        <p className="relative text-xs text-muted-foreground">Self-service IVR builder · Real-time DTMF routing · Browser softphone</p>
      </aside>

      <main className="flex flex-col">
        <div className="flex items-center justify-between p-5 lg:justify-end">
          <div className="flex items-center gap-2.5 lg:hidden">
            {brandLogo("h-8 w-8")}
            <span className="text-[15px] font-semibold tracking-tight">{brandName}</span>
          </div>
          <ThemeToggle />
        </div>

        <div className="flex flex-1 items-center justify-center px-6 pb-16">
          <div className="w-full max-w-sm animate-fade-up">
            <h2 className="text-2xl font-semibold tracking-tight">
              {mode === "signup" ? "Create your workspace" : "Welcome back"}
            </h2>
            <p className="mt-1.5 text-sm text-muted-foreground">
              {mode === "signup"
                ? "Provision your extension and launch IVR flows."
                : mode === "otp"
                  ? `Get a one-time code on WhatsApp to sign in to ${brandName}.`
                  : `Sign in to ${brandName} with your extension or mobile number.`}
            </p>

            <div className="mt-8 space-y-5">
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
                <form onSubmit={handlePasswordLogin} className="space-y-4">
                  <FormField label="Extension / Phone" error={fieldErrors.username}>
                    <Input
                      className="h-10"
                      placeholder="1001 or 9876543210"
                      value={extension}
                      onChange={(e) => setExtension(e.target.value)}
                      autoComplete="username"
                    />
                  </FormField>
                  <FormField label="Password" error={fieldErrors.password}>
                    <Input
                      className="h-10"
                      type="password"
                      placeholder="••••••••"
                      value={password}
                      onChange={(e) => setPassword(e.target.value)}
                      autoComplete="current-password"
                    />
                  </FormField>
                  {error && alertBox(error, "error")}
                  <Button type="submit" className="h-10 w-full" disabled={loading}>
                    {loading ? "Connecting…" : "Sign in"}
                  </Button>
                </form>
              )}

              {mode === "otp" && (
                <form onSubmit={(e) => submitOtpOrSignup(e, "login")} className="space-y-4">
                  <FormField label="Mobile number" error={fieldErrors.mobile}>
                    {indianMobileInput}
                  </FormField>
                  {!otpSent && (
                    <p className="text-xs text-muted-foreground">
                      OTP sign-in is available for Indian numbers. Outside India, use Password.
                    </p>
                  )}
                  {otpSent && (
                    <FormField label="Verification code" error={fieldErrors.code}>
                      <Input
                        className="h-10"
                        inputMode="numeric"
                        placeholder="6-digit code"
                        value={code}
                        onChange={(e) => setCode(e.target.value)}
                        autoComplete="one-time-code"
                      />
                    </FormField>
                  )}
                  {info && alertBox(info, "info")}
                  {error && alertBox(error, "error")}
                  <Button type="submit" className="h-10 w-full" disabled={loading}>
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
                <form onSubmit={(e) => submitOtpOrSignup(e, "signup")} className="space-y-4">
                  {passwordSignup && (
                    <FormField label="Are you from India?">
                      <SegmentedTabs
                        value={region}
                        onChange={switchRegion}
                        className="grid w-full grid-cols-2"
                        options={[
                          { value: "india", label: "Yes" },
                          { value: "other", label: "No, outside India" },
                        ]}
                      />
                    </FormField>
                  )}
                  <FormField label="Full name" error={fieldErrors.name}>
                    <Input
                      className="h-10"
                      placeholder="Alex Morgan"
                      value={name}
                      onChange={(e) => setName(e.target.value)}
                      disabled={otpSent}
                      autoComplete="name"
                    />
                  </FormField>
                  <FormField label="Mobile number" error={fieldErrors.mobile}>
                    {region === "india" ? (
                      indianMobileInput
                    ) : (
                      <PhoneInput
                        value={mobile}
                        countryCode={countryCode}
                        onValueChange={setMobile}
                        onCountryCodeChange={setCountryCode}
                        placeholder="Mobile number"
                      />
                    )}
                  </FormField>
                  {passwordSignup ? (
                    <FormField label="Password" error={fieldErrors.password}>
                      <Input
                        className="h-10"
                        type="password"
                        placeholder="••••••••"
                        value={password}
                        onChange={(e) => setPassword(e.target.value)}
                        autoComplete="new-password"
                      />
                    </FormField>
                  ) : (
                    !otpSent && (
                      <p className="text-xs text-muted-foreground">
                        We&apos;ll send a code to your WhatsApp. Once you&apos;re in, your password arrives there too.
                      </p>
                    )
                  )}
                  {otpSent && (
                    <FormField label="Verification code" error={fieldErrors.code}>
                      <Input
                        className="h-10"
                        inputMode="numeric"
                        placeholder="6-digit code"
                        value={code}
                        onChange={(e) => setCode(e.target.value)}
                        autoComplete="one-time-code"
                      />
                    </FormField>
                  )}
                  {info && alertBox(info, "info")}
                  {error && alertBox(error, "error")}
                  <Button type="submit" className="h-10 w-full" disabled={loading}>
                    {loading
                      ? "Please wait…"
                      : passwordSignup || otpSent
                        ? "Create account"
                        : "Send code on WhatsApp"}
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
            </div>
          </div>
        </div>
      </main>
    </div>
  );
}
