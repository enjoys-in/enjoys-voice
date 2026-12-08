-- Store Indian mobiles in E.164 (+91XXXXXXXXXX) so OTP login and signup
-- match legacy rows. Skips any row whose +91 form already exists (unique index).
UPDATE users u
SET mobile = '+91' || u.mobile
WHERE u.mobile ~ '^[6-9][0-9]{9}$'
  AND NOT EXISTS (SELECT 1 FROM users o WHERE o.mobile = '+91' || u.mobile);

UPDATE users u
SET mobile = '+' || u.mobile
WHERE u.mobile ~ '^91[6-9][0-9]{9}$'
  AND NOT EXISTS (SELECT 1 FROM users o WHERE o.mobile = '+' || u.mobile);
