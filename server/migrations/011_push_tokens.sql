-- Device push tokens for waking the mobile app on incoming calls.
CREATE TABLE IF NOT EXISTS push_tokens (
  token      VARCHAR(512) PRIMARY KEY,
  extension  VARCHAR(20)  NOT NULL,
  platform   VARCHAR(16)  NOT NULL,
  created_at TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_push_tokens_extension ON push_tokens (extension);
