package voicehook

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// TwilioSignature is Twilio's X-Twilio-Signature for a request to fullURL
// with POST form params: base64 HMAC-SHA1 of the URL followed by each
// parameter's name and value, sorted by name.
func TwilioSignature(authToken, fullURL string, form url.Values) string {
	var b strings.Builder
	b.WriteString(fullURL)
	keys := make([]string, 0, len(form))
	for k := range form {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range form[k] {
			b.WriteString(k)
			b.WriteString(v)
		}
	}
	mac := hmac.New(sha1.New, []byte(authToken))
	mac.Write([]byte(b.String()))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// PlivoSignatureV2 is Plivo's X-Plivo-Signature-V2: base64 HMAC-SHA256 of
// the URL without its query string, followed by the nonce.
func PlivoSignatureV2(authToken, fullURL, nonce string) string {
	if u, err := url.Parse(fullURL); err == nil {
		fullURL = u.Scheme + "://" + u.Host + u.Path
	}
	mac := hmac.New(sha256.New, []byte(authToken))
	mac.Write([]byte(fullURL + nonce))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// verify checks the provider's signature on r, whose form is parsed, as a
// request to fullURL.
func verify(provider, authToken, fullURL string, r *http.Request) bool {
	switch provider {
	case "plivo":
		got := r.Header.Get("X-Plivo-Signature-V2")
		want := PlivoSignatureV2(authToken, fullURL, r.Header.Get("X-Plivo-Signature-V2-Nonce"))
		return got != "" && hmac.Equal([]byte(got), []byte(want))
	default:
		got := r.Header.Get("X-Twilio-Signature")
		want := TwilioSignature(authToken, fullURL, r.PostForm)
		return got != "" && hmac.Equal([]byte(got), []byte(want))
	}
}
