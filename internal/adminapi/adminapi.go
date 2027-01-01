/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package adminapi writes clients through the Client Admin API v2 of one
// Keycloak.
package adminapi

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Server is where a Keycloak answers and who is trusted there.
type Server struct {
	// URL ends before /realms and /admin.
	URL string
	// Certificate is the server's tls.crt. Over HTTPS only a server that shows
	// its first certificate is trusted, whatever name it carries.
	Certificate []byte
	// ClientCertificate is presented if the server asks for one, or nil.
	ClientCertificate *tls.Certificate
	// Private holds values no error may repeat.
	Private []string
	// Dial replaces the network's dialer. Tests set it; nil is the network.
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
}

// API is a signed-in connection to a Keycloak.
type API struct {
	http    *http.Client
	url     string
	token   string
	private []string
}

// SignIn signs in at the realm master with a service account.
func SignIn(ctx context.Context, server Server, clientID, clientSecret string) (*API, error) {
	// No Proxy: the server's Service is in the cluster.
	transport := &http.Transport{DisableKeepAlives: true, DialContext: server.Dial}
	if strings.HasPrefix(server.URL, "https:") {
		config, err := server.tlsConfig()
		if err != nil {
			return nil, err
		}
		transport.TLSClientConfig = config
	}
	a := &API{
		url:     server.URL,
		private: append([]string{clientID, clientSecret}, server.Private...),
		http: &http.Client{
			Transport: transport,
			Timeout:   10 * time.Second,
			// A redirect would send the credentials to another address.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {clientID}, "client_secret": {clientSecret}}
	var answer struct {
		Token string `json:"access_token"`
	}
	_, err := a.do(ctx, http.MethodPost, "/realms/master/protocol/openid-connect/token",
		"application/x-www-form-urlencoded", []byte(form.Encode()), &answer)
	if err != nil {
		return nil, fmt.Errorf("could not sign in: %w", err)
	}
	a.token = answer.Token
	a.private = append(a.private, answer.Token)
	return a, nil
}

func (s Server) tlsConfig() (*tls.Config, error) {
	block, _ := pem.Decode(s.Certificate)
	if block == nil {
		return nil, errors.New("the server's tls.crt holds no certificate")
	}
	config := &tls.Config{
		MinVersion: tls.VersionTLS12,
		// VerifyConnection compares the certificate itself.
		InsecureSkipVerify: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			if !bytes.Equal(state.PeerCertificates[0].Raw, block.Bytes) {
				return errors.New("the server's certificate is not the one in tls.crt")
			}
			return nil
		},
	}
	if cert := s.ClientCertificate; cert != nil {
		// Sent even if its issuer is not among those the server names, so that
		// the server's refusal says what is wrong.
		config.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return cert, nil }
	}
	return config, nil
}

// Find returns the server's identifier of the client and its representation, or
// "" and nil if the server has none. It asks by the ID's own path, so that the server matches the ID as it
// does on a write: its database may not tell upper from lower case.
func (a *API) Find(ctx context.Context, realm, clientID string) (string, []byte, error) {
	var answer json.RawMessage
	status, err := a.do(ctx, http.MethodGet, clientPath(realm, clientID), "", nil, &answer)
	switch {
	case status == http.StatusNotFound:
		return "", nil, nil
	case err != nil:
		return "", nil, fmt.Errorf("could not look up the client: %w", err)
	}
	var found representation
	if err := json.Unmarshal(answer, &found); err != nil {
		return "", nil, errors.New("could not look up the client: the server's answer is not the expected JSON")
	}
	// An answer without one must not read as no client: it would be written
	// over without the take-over annotation.
	if found.UUID == "" {
		return "", nil, errors.New("could not look up the client: the server's answer has no uuid")
	}
	return found.UUID, answer, nil
}

// Put creates or replaces the client and returns its identifier. secret is the
// client secret within body, or "".
func (a *API) Put(ctx context.Context, realm, clientID string, body []byte, secret string) (string, error) {
	var saved representation
	_, err := a.do(ctx, http.MethodPut, clientPath(realm, clientID), "application/json", body, &saved, secret)
	if err != nil {
		return "", fmt.Errorf("could not write the client: %w", err)
	}
	return saved.UUID, nil
}

// Delete deletes the client. One that is not there counts as deleted.
func (a *API) Delete(ctx context.Context, realm, clientID string) error {
	status, err := a.do(ctx, http.MethodDelete, clientPath(realm, clientID), "", nil, nil)
	if err != nil && status != http.StatusNotFound {
		return fmt.Errorf("could not delete the client: %w", err)
	}
	return nil
}

type representation struct {
	UUID string `json:"uuid"`
}

func clientPath(realm, clientID string) string {
	return "/admin/api/" + url.PathEscape(realm) + "/clients/v2/" + url.PathEscape(clientID)
}

// answerError is a request the server itself refused.
type answerError struct{ text string }

func (e *answerError) Error() string { return e.text }

// Answered reports whether the server answered and refused, so that it did not
// do what was asked. Without an answer it may have.
func Answered(err error) bool {
	_, ok := errors.AsType[*answerError](err)
	return ok
}

// do sends one request and returns the answer's status. Its errors reach the
// resource's status and the logs, so they name no URL and repeat nothing
// private.
func (a *API) do(ctx context.Context, method, path, contentType string, body []byte, into any,
	private ...string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, method, a.url+path, bytes.NewReader(body))
	if err != nil {
		return 0, errors.New("the server's address is not a valid URL")
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if a.token != "" {
		req.Header.Set("Authorization", "Bearer "+a.token)
	}
	res, err := a.http.Do(req)
	if err != nil {
		if requestErr, ok := errors.AsType[*url.Error](err); ok {
			// The URL can hold a path read from a Secret.
			err = requestErr.Err
		}
		return 0, err
	}
	defer func() { _ = res.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return res.StatusCode, fmt.Errorf("could not read the server's answer: %w", err)
	}
	if res.StatusCode/100 != 2 {
		return res.StatusCode, &answerError{fmt.Sprintf("the server answered %d%s", res.StatusCode,
			shown(answer, append(private, a.private...)))}
	}
	if into == nil {
		return res.StatusCode, nil
	}
	if err := json.Unmarshal(answer, into); err != nil {
		return res.StatusCode, errors.New("the server's answer is not the expected JSON")
	}
	return res.StatusCode, nil
}

// shown returns the start of an error answer, or nothing of it if it repeats a
// private value.
func shown(answer []byte, private []string) string {
	// Read as JSON too, so that no way of escaping hides a value.
	var decoded any
	_ = json.Unmarshal(answer, &decoded)
	for _, value := range private {
		if value != "" && (bytes.Contains(answer, []byte(value)) || holds(decoded, value)) {
			return " (its text is left out, as it repeats a private value)"
		}
	}
	if len(answer) == 0 {
		return ""
	}
	return fmt.Sprintf(": %.300s", answer)
}

// holds reports whether a string anywhere in the decoded JSON contains value.
func holds(decoded any, value string) bool {
	switch d := decoded.(type) {
	case string:
		return strings.Contains(d, value)
	case []any:
		return slices.ContainsFunc(d, func(v any) bool { return holds(v, value) })
	case map[string]any:
		for key, v := range d {
			if strings.Contains(key, value) || holds(v, value) {
				return true
			}
		}
	}
	return false
}
