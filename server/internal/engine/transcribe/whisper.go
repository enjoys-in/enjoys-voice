package transcribe

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const errBodyLimit = 200

// Whisper is a client for an OpenAI-compatible transcription server such as
// speaches (faster-whisper).
type Whisper struct {
	url      string
	model    string
	language string
	client   *http.Client

	mu    sync.Mutex
	ready bool
}

func NewWhisper(baseURL, model, language string, client *http.Client) *Whisper {
	return &Whisper{url: baseURL, model: model, language: language, client: client}
}

// Transcribe uploads the WAV file, streaming it from disk, and returns the
// recognised text.
func (w *Whisper) Transcribe(ctx context.Context, file string) (string, error) {
	if err := w.ensureModel(ctx); err != nil {
		return "", err
	}
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer f.Close()

	pr, pw := io.Pipe()
	form := multipart.NewWriter(pw)
	go func() { pw.CloseWithError(w.writeForm(form, f)) }()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.url+"/v1/audio/transcriptions", pr)
	if err != nil {
		pr.Close()
		return "", err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	res, err := w.client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return "", fmt.Errorf("whisper %d: %s", res.StatusCode, readSome(res.Body))
	}
	var out struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.Text), nil
}

func (w *Whisper) writeForm(form *multipart.Writer, f *os.File) error {
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename=%q`, filepath.Base(f.Name())))
	h.Set("Content-Type", "audio/wav")
	part, err := form.CreatePart(h)
	if err != nil {
		return err
	}
	if _, err := io.Copy(part, f); err != nil {
		return err
	}
	fields := [][2]string{{"model", w.model}, {"response_format", "json"}}
	if w.language != "" {
		fields = append(fields, [2]string{"language", w.language})
	}
	for _, kv := range fields {
		if err := form.WriteField(kv[0], kv[1]); err != nil {
			return err
		}
	}
	return form.Close()
}

// ensureModel asks the server to install the model once; speaches only
// serves installed models and installing is idempotent. Servers without
// the endpoint answer an error, which is fine. Only an unreachable server
// is retried next time.
func (w *Whisper) ensureModel(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ready {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.url+"/v1/models/"+w.model, nil)
	if err != nil {
		return err
	}
	res, err := w.client.Do(req)
	if err != nil {
		return fmt.Errorf("whisper model install: %w", err)
	}
	res.Body.Close()
	w.ready = true
	return nil
}

func readSome(r io.Reader) string {
	b, _ := io.ReadAll(io.LimitReader(r, errBodyLimit))
	return strings.TrimSpace(string(b))
}
