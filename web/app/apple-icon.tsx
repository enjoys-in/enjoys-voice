import { ImageResponse } from "next/og";

// iOS home-screen icon. Next.js serves this at /apple-icon and emits
// <link rel="apple-touch-icon" sizes="180x180"> automatically.
export const runtime = "nodejs";
export const size = { width: 180, height: 180 };
export const contentType = "image/png";

export default function AppleIcon() {
  return new ImageResponse(
    (
      <div
        style={{
          width: "100%",
          height: "100%",
          display: "flex",
          alignItems: "center",
          justifyContent: "center",
          background: "linear-gradient(135deg, #6366f1, #8b5cf6)",
        }}
      >
        <svg width="112" height="112" viewBox="0 0 64 64">
          <path
            fill="#fff"
            d="M23.3 18.2c-1.2-1.2-3.2-1.1-4.3.2l-2.1 2.4c-1 1.1-1.2 2.7-.6 4.1 4.4 9.9 12.4 17.9 22.3 22.3 1.4.6 3 .4 4.1-.6l2.4-2.1c1.3-1.1 1.4-3.1.2-4.3l-4-4c-1-1-2.6-1.1-3.8-.3l-2 1.4c-3.3-2-6-4.7-8-8l1.4-2c.8-1.2.7-2.8-.3-3.8l-4-4z"
          />
          <path fill="none" stroke="#fff" strokeWidth="2.6" strokeLinecap="round" opacity="0.9" d="M40 20a10 10 0 0 1 0 14" />
          <path fill="none" stroke="#fff" strokeWidth="2.6" strokeLinecap="round" opacity="0.55" d="M44.5 15.5a16 16 0 0 1 0 23" />
        </svg>
      </div>
    ),
    { ...size },
  );
}
