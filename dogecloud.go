package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

const apiBase = "https://api.dogecloud.com"

var httpClient = &http.Client{Timeout: 30 * time.Second}

// sign implements the DogeCloud AccessToken: hex(HMAC-SHA1(secret, uri + "\n" + body)).
func sign(secretKey, requestURI string, body []byte) string {
	m := hmac.New(sha1.New, []byte(secretKey))
	m.Write([]byte(requestURI))
	m.Write([]byte("\n"))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

type apiResponse struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

func callAPI(cfg *Config, path, contentType string, body []byte, out any) error {
	req, err := http.NewRequest(http.MethodPost, apiBase+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "TOKEN "+cfg.AccessKey+":"+sign(cfg.SecretKey, path, body))

	var resp *http.Response
	for attempt := 0; ; attempt++ {
		req.Body = io.NopCloser(bytes.NewReader(body))
		resp, err = httpClient.Do(req)
		if err == nil && resp.StatusCode < 500 {
			break
		}
		if err == nil {
			resp.Body.Close()
			err = fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		if attempt == 2 {
			return fmt.Errorf("%s: %w", path, err)
		}
		time.Sleep(time.Duration(1<<attempt) * time.Second)
	}
	defer resp.Body.Close()

	var r apiResponse
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return fmt.Errorf("%s: decode response: %w", path, err)
	}
	if r.Code != 200 {
		return fmt.Errorf("%s: code %d: %s", path, r.Code, r.Msg)
	}
	if out != nil {
		return json.Unmarshal(r.Data, out)
	}
	return nil
}

type tmpToken struct {
	Credentials struct {
		AccessKeyID     string `json:"accessKeyId"`
		SecretAccessKey string `json:"secretAccessKey"`
		SessionToken    string `json:"sessionToken"`
	} `json:"Credentials"`
	ExpiredAt int64 `json:"ExpiredAt"`
	Buckets   []struct {
		Name       string `json:"name"`
		S3Bucket   string `json:"s3Bucket"`
		S3Endpoint string `json:"s3Endpoint"`
	} `json:"Buckets"`
	// Scope and Owner are not part of the API response; stored so that a config
	// or account change invalidates the cache.
	Scope string `json:"scope"`
	Owner string `json:"owner"`
}

// keyFingerprint identifies the account without storing the AccessKey itself.
func keyFingerprint(accessKey string) string {
	sum := sha256.Sum256([]byte("dogeup-token-owner:" + accessKey))
	return hex.EncodeToString(sum[:8])
}

func loadCachedToken(path, scope, owner string) *tmpToken {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var t tmpToken
	if json.Unmarshal(b, &t) != nil || t.Scope != scope || t.Owner != owner ||
		time.Until(time.Unix(t.ExpiredAt, 0)) <= 5*time.Minute {
		return nil
	}
	return &t
}

// getToken returns OSS_FULL temporary credentials scoped to bucket:prefix*,
// reusing a cached token while it has more than 5 minutes left.
func getToken(cfg *Config) (*tmpToken, error) {
	scope := cfg.Bucket + ":" + cfg.Prefix + "*"
	owner := keyFingerprint(cfg.AccessKey)
	cachePath := filepath.Join(cacheDir(), "token.json")

	if t := loadCachedToken(cachePath, scope, owner); t != nil {
		return t, nil
	}

	body, _ := json.Marshal(map[string]any{
		"channel": "OSS_FULL",
		"scopes":  []string{scope},
		"ttl":     7200,
	})
	var t tmpToken
	if err := callAPI(cfg, "/auth/tmp_token.json", "application/json", body, &t); err != nil {
		return nil, err
	}
	t.Scope, t.Owner = scope, owner

	if err := os.MkdirAll(cacheDir(), 0o700); err == nil {
		b, _ := json.Marshal(t)
		_ = os.WriteFile(cachePath, b, 0o600)
	}
	return &t, nil
}

func refreshCDN(cfg *Config, urls ...string) (string, error) {
	list, _ := json.Marshal(urls)
	body := []byte(url.Values{"rtype": {"url"}, "urls": {string(list)}}.Encode())
	var out struct {
		TaskID string `json:"task_id"`
	}
	err := callAPI(cfg, "/cdn/refresh/add.json", "application/x-www-form-urlencoded", body, &out)
	return out.TaskID, err
}
