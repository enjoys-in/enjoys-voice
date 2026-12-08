package service

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"fmt"
	"log"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
	"github.com/enjoys-in/enjoys-voice/api/internal/repository"
)

const (
	otpTTL         = 5 * time.Minute  // how long a code stays valid
	otpCooldown    = 60 * time.Second // min gap between code requests
	otpMaxAttempts = 5                // wrong tries before a code is burned
	otpDigits      = 6
)

var ist = time.FixedZone("IST", 5*3600+30*60)

type otpService struct {
	auth     AuthService
	userRepo repository.UserRepository
	sms      SMSSender
	cache    cache.Cache
	devEcho  bool
	daily    int64
}

// NewOTPService builds the OTP service. sms delivers codes (when configured);
// devEcho logs codes to the console for local development when no gateway is
// set up; dailyLimit caps codes sent per IST day (0 = unlimited). auth is reused
// so signup-via-OTP shares the exact account-creation logic.
func NewOTPService(auth AuthService, ur repository.UserRepository, sms SMSSender, c cache.Cache, devEcho bool, dailyLimit int) OTPService {
	return &otpService{auth: auth, userRepo: ur, sms: sms, cache: c, devEcho: devEcho, daily: int64(dailyLimit)}
}

func otpCodeKey(purpose, mobile string) string     { return "otp:" + purpose + ":" + mobile }
func otpAttemptsKey(purpose, mobile string) string { return "otp:att:" + purpose + ":" + mobile }
func otpCooldownKey(purpose, mobile string) string { return "otp:cd:" + purpose + ":" + mobile }

// otpDay returns today's IST counter key and the time left until IST midnight,
// so each day's count expires with the day.
func otpDay() (string, time.Duration) {
	now := time.Now().In(ist)
	y, m, d := now.Date()
	return "otp:daily:" + now.Format("2006-01-02"), time.Date(y, m, d+1, 0, 0, 0, 0, ist).Sub(now)
}

// smsAvailable reports whether a code can actually be delivered (real gateway
// or the dev console echo). Used to keep both login branches (existing vs not)
// returning the same 503 when delivery is impossible, avoiding enumeration.
func (s *otpService) smsAvailable() bool {
	return s.sms.SMSEnabled() || s.devEcho
}

// genCode returns a zero-padded numeric OTP of otpDigits length using crypto/rand.
func genCode() (string, error) {
	max := big.NewInt(1)
	for i := 0; i < otpDigits; i++ {
		max.Mul(max, big.NewInt(10))
	}
	n, err := rand.Int(rand.Reader, max)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%0*d", otpDigits, n.Int64()), nil
}

// issue generates, stores and sends a code for (purpose, mobile), enforcing the
// per-number cooldown. It is the single place codes are minted.
func (s *otpService) issue(ctx context.Context, purpose, mobile string) error {
	if !s.smsAvailable() {
		return ErrOTPUnavailable
	}
	if exists, _ := s.cache.Exists(ctx, otpCooldownKey(purpose, mobile)); exists {
		return ErrOTPCooldown
	}
	dayKey, dayLeft := otpDay()
	if s.daily > 0 {
		n, err := s.cache.IncrBy(ctx, dayKey, 1, dayLeft)
		if err != nil {
			return err
		}
		if n > s.daily {
			_, _ = s.cache.IncrBy(ctx, dayKey, -1, dayLeft)
			return ErrOTPDailyLimit
		}
	}

	code, err := genCode()
	if err != nil {
		return err
	}
	if err := s.cache.Set(ctx, otpCodeKey(purpose, mobile), code, otpTTL); err != nil {
		return err
	}
	_ = s.cache.Del(ctx, otpAttemptsKey(purpose, mobile)) // reset attempts for the new code

	if err := s.send(ctx, mobile, code); err != nil {
		_ = s.cache.Del(ctx, otpCodeKey(purpose, mobile))
		if s.daily > 0 {
			_, _ = s.cache.IncrBy(ctx, dayKey, -1, dayLeft)
		}
		return err
	}

	// Start the cooldown only after a successful send.
	_ = s.cache.Set(ctx, otpCooldownKey(purpose, mobile), "1", otpCooldown)
	return nil
}

// send delivers the code via the SMS gateway, or logs it to the console when
// running with OTP_DEV_ECHO and no gateway. The code is never returned to the
// client.
func (s *otpService) send(ctx context.Context, mobile, code string) error {
	body := fmt.Sprintf("Your verification code is %s. It expires in 5 minutes.", code)
	if s.sms.SMSEnabled() {
		return s.sms.SendSMS(ctx, mobile, body)
	}
	if s.devEcho {
		log.Printf("[otp] dev echo — code for %s: %s", mobile, code)
		return nil
	}
	return ErrOTPUnavailable
}

// verify checks a submitted code in constant time, burning it on success and
// enforcing a max-attempts cap to bound brute force within the TTL window.
func (s *otpService) verify(ctx context.Context, purpose, mobile, code string) error {
	stored, _ := s.cache.Get(ctx, otpCodeKey(purpose, mobile))
	if stored == "" {
		return ErrOTPInvalid // none issued or expired
	}

	attemptsKey := otpAttemptsKey(purpose, mobile)
	attempts := 0
	if v, _ := s.cache.Get(ctx, attemptsKey); v != "" {
		attempts, _ = strconv.Atoi(v)
	}
	if attempts >= otpMaxAttempts {
		_ = s.cache.Del(ctx, otpCodeKey(purpose, mobile), attemptsKey)
		return ErrOTPInvalid
	}

	if subtle.ConstantTimeCompare([]byte(stored), []byte(strings.TrimSpace(code))) != 1 {
		_ = s.cache.Set(ctx, attemptsKey, strconv.Itoa(attempts+1), otpTTL)
		return ErrOTPInvalid
	}

	// Success: burn the code and clear related keys.
	_ = s.cache.Del(ctx, otpCodeKey(purpose, mobile), attemptsKey, otpCooldownKey(purpose, mobile))
	return nil
}

func (s *otpService) RequestSignupOTP(ctx context.Context, mobile string) error {
	m := normalizeMobile(mobile)
	if !isIndianMobile(m) {
		return ErrOTPIndiaOnly
	}
	if existing, _ := s.userRepo.GetByMobile(ctx, m); existing != nil {
		return ErrMobileRegistered
	}
	return s.issue(ctx, "signup", m)
}

func (s *otpService) VerifySignupOTP(ctx context.Context, name, mobile, password, code string) (*models.User, error) {
	m := normalizeMobile(mobile)
	if err := s.verify(ctx, "signup", m, code); err != nil {
		return nil, err
	}
	generated := password == ""
	if generated {
		var err error
		if password, err = genPassword(); err != nil {
			return nil, err
		}
	}
	// Account creation (extension, default settings, cache warming) lives in one
	// place. Signup re-checks the number, so a race that registered it between
	// request and verify surfaces as its "already registered" error.
	user, err := s.auth.Signup(ctx, name, mobile, password)
	if err != nil {
		if strings.Contains(err.Error(), "already registered") {
			return nil, ErrMobileRegistered
		}
		return nil, err
	}
	if !generated {
		password = ""
	}
	s.sendAccountDetails(user, password)
	return user, nil
}

// nationalNumber is the number as the user types it at login (9876543210).
func nationalNumber(e164 string) string { return strings.TrimPrefix(e164, "+91") }

// passwordChars leaves out look-alikes (0/O, 1/l/I) since the password is
// read off a phone and typed in.
const passwordChars = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// genPassword is the starting password of an OTP signup, sent to the user
// with their login details.
func genPassword() (string, error) {
	b := make([]byte, 10)
	limit := big.NewInt(int64(len(passwordChars)))
	for i := range b {
		n, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return "", err
		}
		b[i] = passwordChars[n.Int64()]
	}
	return string(b), nil
}

func accountMessage(extension, login, password string) string {
	msg := fmt.Sprintf("Your account is ready.\nExtension: %s\nLogin: %s or %s", extension, login, extension)
	if password != "" {
		msg += "\nPassword: " + password
	}
	return msg
}

// sendAccountDetails tells the new user their login over WhatsApp (or SMS).
// It runs after the response so a slow relay never delays signup, and a
// failure only costs the message, not the account.
func (s *otpService) sendAccountDetails(user *models.User, password string) {
	text := accountMessage(user.Extension, nationalNumber(user.Mobile), password)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := s.sms.SendSMS(ctx, user.Mobile, text); err != nil {
			log.Printf("[otp] account details for ext %s not delivered: %v", user.Extension, err)
		}
	}()
}

func (s *otpService) RequestLoginOTP(ctx context.Context, mobile string) error {
	// Gate on delivery first so a missing gateway returns the same 503 whether
	// or not the number has an account (no enumeration via error codes).
	if !s.smsAvailable() {
		return ErrOTPUnavailable
	}
	m := normalizeMobile(mobile)
	if !isIndianMobile(m) {
		return ErrOTPIndiaOnly
	}
	user, _ := s.userRepo.GetByMobile(ctx, m)
	if user == nil {
		return nil // report success but send nothing
	}
	return s.issue(ctx, "login", m)
}

func (s *otpService) VerifyLoginOTP(ctx context.Context, mobile, code string) (*models.User, error) {
	m := normalizeMobile(mobile)
	if err := s.verify(ctx, "login", m, code); err != nil {
		return nil, err
	}
	user, err := s.userRepo.GetByMobile(ctx, m)
	if err != nil || user == nil {
		return nil, ErrOTPInvalid
	}
	return user, nil
}
