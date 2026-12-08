package tts

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Voice is one voice a provider offers.
type Voice struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Language string `json:"language,omitempty"`
	Gender   string `json:"gender,omitempty"`
}

const cartesiaPages = 10

// Voices lists a provider's voices: live from Kokoro and Cartesia, a curated
// list for the others.
func Voices(ctx context.Context, provider string, cfg Config) ([]Voice, error) {
	if err := cfg.Check(provider); err != nil {
		return nil, err
	}
	switch provider {
	case "kokoro":
		return listKokoro(ctx, cfg.httpClient(), strings.TrimRight(cfg.KokoroURL, "/")+kokoroVoices)
	case "cartesia":
		return listCartesia(ctx, cfg.httpClient(), cartesiaAPI+"/voices", cartesiaHeader(cfg.CartesiaKey, cmp.Or(cfg.CartesiaVersion, cartesiaVersion)))
	}
	return curated[provider], nil
}

// listKokoro reads Kokoro-FastAPI's voices, which are names ("af_heart") in
// older releases and {id, name} objects in newer ones.
func listKokoro(ctx context.Context, c *http.Client, endpoint string) ([]Voice, error) {
	var out struct {
		Voices []json.RawMessage `json:"voices"`
	}
	if err := getJSON(ctx, c, endpoint, http.Header{}, &out); err != nil {
		return nil, fmt.Errorf("kokoro voices: %w", err)
	}
	voices := make([]Voice, 0, len(out.Voices))
	for _, raw := range out.Voices {
		var v Voice
		if json.Unmarshal(raw, &v.ID) != nil {
			_ = json.Unmarshal(raw, &v)
		}
		if v.ID != "" {
			voices = append(voices, describeKokoro(v.ID))
		}
	}
	return voices, nil
}

var (
	kokoroLanguages = map[byte]string{'a': "en-US", 'b': "en-GB", 'e': "es", 'f': "fr", 'h': "hi", 'i': "it", 'j': "ja", 'p': "pt-BR", 'z': "zh"}
	kokoroGenders   = map[byte]string{'f': "female", 'm': "male"}
)

// describeKokoro reads language and gender from the id: "bf_emma" is a
// British English female voice.
func describeKokoro(id string) Voice {
	v := Voice{ID: id, Name: id}
	if len(id) > 3 && id[2] == '_' {
		v.Language, v.Gender = kokoroLanguages[id[0]], kokoroGenders[id[1]]
		v.Name = strings.ToUpper(id[3:4]) + id[4:]
	}
	return v
}

func listCartesia(ctx context.Context, c *http.Client, endpoint string, header http.Header) ([]Voice, error) {
	voices := []Voice{}
	q := url.Values{"limit": {"100"}}
	for range cartesiaPages {
		var page struct {
			Data []struct {
				ID       string `json:"id"`
				Name     string `json:"name"`
				Language string `json:"language"`
				Gender   string `json:"gender"`
				Status   string `json:"status"`
			} `json:"data"`
			HasMore  bool   `json:"has_more"`
			NextPage string `json:"next_page"`
		}
		if err := getJSON(ctx, c, endpoint+"?"+q.Encode(), header, &page); err != nil {
			return nil, fmt.Errorf("cartesia voices: %w", err)
		}
		for _, v := range page.Data {
			if v.Status != "archived" {
				voices = append(voices, Voice{ID: v.ID, Name: v.Name, Language: v.Language, Gender: genders[v.Gender]})
			}
		}
		if !page.HasMore || page.NextPage == "" {
			break
		}
		q.Set("starting_after", page.NextPage)
	}
	return voices, nil
}

var genders = map[string]string{"feminine": "female", "masculine": "male", "gender_neutral": "neutral"}

// curated voices for providers without a voice list API; Sarvam's are the
// bulbul:v2 speakers.
var curated = map[string][]Voice{
	"deepgram": {
		{ID: "aura-2-thalia-en", Name: "Thalia", Language: "en-US", Gender: "female"},
		{ID: "aura-2-andromeda-en", Name: "Andromeda", Language: "en-US", Gender: "female"},
		{ID: "aura-2-helena-en", Name: "Helena", Language: "en-US", Gender: "female"},
		{ID: "aura-2-luna-en", Name: "Luna", Language: "en-US", Gender: "female"},
		{ID: "aura-2-pandora-en", Name: "Pandora", Language: "en-GB", Gender: "female"},
		{ID: "aura-2-apollo-en", Name: "Apollo", Language: "en-US", Gender: "male"},
		{ID: "aura-2-arcas-en", Name: "Arcas", Language: "en-US", Gender: "male"},
		{ID: "aura-2-orion-en", Name: "Orion", Language: "en-US", Gender: "male"},
		{ID: "aura-2-draco-en", Name: "Draco", Language: "en-GB", Gender: "male"},
	},
	"sarvam": {
		{ID: "anushka", Name: "Anushka", Gender: "female"},
		{ID: "manisha", Name: "Manisha", Gender: "female"},
		{ID: "vidya", Name: "Vidya", Gender: "female"},
		{ID: "arya", Name: "Arya", Gender: "female"},
		{ID: "abhilash", Name: "Abhilash", Gender: "male"},
		{ID: "karun", Name: "Karun", Gender: "male"},
		{ID: "hitesh", Name: "Hitesh", Gender: "male"},
	},
	"speechmatics": {
		{ID: "sarah", Name: "Sarah", Language: "en-GB", Gender: "female"},
		{ID: "theo", Name: "Theo", Language: "en-GB", Gender: "male"},
		{ID: "megan", Name: "Megan", Language: "en-US", Gender: "female"},
		{ID: "jack", Name: "Jack", Language: "en-US", Gender: "male"},
	},
}
