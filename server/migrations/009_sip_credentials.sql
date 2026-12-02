-- Per-user SIP passwords for digest authentication, encrypted at rest.
CREATE TABLE IF NOT EXISTS sip_credentials (
  extension  VARCHAR(20) PRIMARY KEY,
  secret_enc TEXT        NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
