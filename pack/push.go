package pack

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// registry speaks the Docker Registry HTTP API v2 to one repository.
type registry struct {
	base   *url.URL // https://<host>
	repo   string   // e.g. lookout
	user   string
	pass   string // the token
	client *http.Client
	auth   string // Authorization header once known
}

func newRegistry(addr, repo, user, pass string) (*registry, error) {
	if !strings.Contains(addr, "://") {
		addr = "https://" + addr
	}
	u, err := url.Parse(strings.TrimSuffix(addr, "/"))
	if err != nil {
		return nil, err
	}
	return &registry{base: u, repo: repo, user: user, pass: pass, client: http.DefaultClient}, nil
}

// do sends a request made by mk; on a 401 it gets credentials from the challenge and tries once more.
func (r *registry) do(mk func() (*http.Request, error)) (*http.Response, error) {
	for try := 0; ; try++ {
		req, err := mk()
		if err != nil {
			return nil, err
		}
		if r.auth != "" {
			req.Header.Set("Authorization", r.auth)
		}
		resp, err := r.client.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusUnauthorized || try > 0 {
			return resp, nil
		}
		challenge := resp.Header.Get("WWW-Authenticate")
		resp.Body.Close()
		if err := r.login(challenge); err != nil {
			return nil, err
		}
	}
}

// login answers a WWW-Authenticate challenge: Basic directly, Bearer by asking the realm for a
// token with the user name and token as basic credentials (as docker login does).
func (r *registry) login(challenge string) error {
	scheme, params, _ := strings.Cut(challenge, " ")
	switch strings.ToLower(scheme) {
	case "basic":
		r.auth = basicAuth(r.user, r.pass)
		return nil
	case "bearer":
	default:
		return fmt.Errorf("registry: unknown auth challenge %q", challenge)
	}
	p := parseParams(params)
	if p["realm"] == "" {
		return fmt.Errorf("registry: bearer challenge without realm")
	}
	u, err := url.Parse(p["realm"])
	if err != nil {
		return err
	}
	q := u.Query()
	if p["service"] != "" {
		q.Set("service", p["service"])
	}
	q.Set("scope", "repository:"+r.repo+":pull,push")
	u.RawQuery = q.Encode()
	req, err := http.NewRequest(http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", basicAuth(r.user, r.pass))
	resp, err := r.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("registry: token request: %s", resp.Status)
	}
	var tok struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tok); err != nil {
		return fmt.Errorf("registry: token answer: %w", err)
	}
	t := tok.Token
	if t == "" {
		t = tok.AccessToken
	}
	if t == "" {
		return fmt.Errorf("registry: empty token")
	}
	r.auth = "Bearer " + t
	return nil
}

func basicAuth(user, pass string) string {
	req, _ := http.NewRequest(http.MethodGet, "/", nil)
	req.SetBasicAuth(user, pass)
	return req.Header.Get("Authorization")
}

// parseParams reads key="value",key2="value2".
func parseParams(s string) map[string]string {
	out := map[string]string{}
	for s = strings.TrimSpace(s); s != ""; {
		k, rest, ok := strings.Cut(s, "=")
		if !ok {
			break
		}
		k = strings.ToLower(strings.TrimSpace(k))
		var v string
		if strings.HasPrefix(rest, `"`) {
			end := strings.Index(rest[1:], `"`)
			if end < 0 {
				v, rest = rest[1:], ""
			} else {
				v, rest = rest[1:1+end], rest[2+end:]
			}
		} else {
			v, rest, _ = strings.Cut(rest, ",")
			rest = "," + rest
		}
		out[k] = v
		s = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rest), ","))
	}
	return out
}

func (r *registry) url(path string) string { return r.base.String() + "/v2/" + r.repo + path }

func failed(resp *http.Response, what string) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	resp.Body.Close()
	return fmt.Errorf("registry: %s: %s %s", what, resp.Status, strings.TrimSpace(string(b)))
}

// pushBlob uploads a blob unless the registry has it already (monolithic upload: POST, then PUT).
func (r *registry) pushBlob(b blob) error {
	d := b.digest()
	resp, err := r.do(func() (*http.Request, error) { return http.NewRequest(http.MethodHead, r.url("/blobs/"+d), nil) })
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	resp, err = r.do(func() (*http.Request, error) { return http.NewRequest(http.MethodPost, r.url("/blobs/uploads/"), nil) })
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusAccepted {
		return failed(resp, "start upload of "+d)
	}
	resp.Body.Close()
	loc, err := r.base.Parse(resp.Header.Get("Location"))
	if err != nil || resp.Header.Get("Location") == "" {
		return fmt.Errorf("registry: upload of %s: no usable Location", d)
	}
	q := loc.Query()
	q.Set("digest", d)
	loc.RawQuery = q.Encode()
	resp, err = r.do(func() (*http.Request, error) {
		req, err := http.NewRequest(http.MethodPut, loc.String(), bytes.NewReader(b.data))
		if err == nil {
			req.Header.Set("Content-Type", "application/octet-stream")
		}
		return req, err
	})
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusCreated {
		return failed(resp, "upload of "+d)
	}
	resp.Body.Close()
	return nil
}

func (r *registry) putManifest(m blob, tag string) error {
	resp, err := r.do(func() (*http.Request, error) {
		req, err := http.NewRequest(http.MethodPut, r.url("/manifests/"+tag), bytes.NewReader(m.data))
		if err == nil {
			req.Header.Set("Content-Type", m.media)
		}
		return req, err
	})
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusCreated {
		return failed(resp, "manifest "+tag)
	}
	resp.Body.Close()
	return nil
}

// push uploads the image's blobs, then its manifest under every tag.
func (r *registry) push(img image, tags []string) error {
	for _, b := range []blob{img.layer, img.config} {
		if err := r.pushBlob(b); err != nil {
			return err
		}
	}
	for _, t := range tags {
		if err := r.putManifest(img.manifest, t); err != nil {
			return err
		}
	}
	return nil
}
