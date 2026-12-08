-- Phone → Browser forwarding used to be stored in pstn_enabled / pstn_mobile,
-- the columns of the Browser → Phone fallback. Only the forwarding screen ever
-- saved them, so move those values to the forwarding columns once.
UPDATE user_settings
SET pstn_forward_enabled = pstn_enabled,
    pstn_forward_target  = COALESCE(pstn_mobile, ''),
    pstn_enabled         = FALSE,
    pstn_mobile          = ''
WHERE pstn_enabled = TRUE OR COALESCE(pstn_mobile, '') <> '';
