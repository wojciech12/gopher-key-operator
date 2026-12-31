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

package controller

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
)

// fakeKeycloak stands in for the two parts of a server the operator calls: the
// token endpoint and the clients of the Client Admin API v2. What it does is
// what Keycloak 26.8.4 does: a GET of an absent client gives 404, a PUT creates
// or replaces the whole client, and a client keeps its identifier until it is
// deleted.
type fakeKeycloak struct {
	server *httptest.Server

	mu sync.Mutex
	// clients holds each client by realm and ID, as "realm/id".
	clients map[string]map[string]any
	made    int
	// puts and deletes count the PUT and DELETE requests carried out, also
	// those whose answer is lost.
	puts, deletes int
	// calls holds "METHOD path" of every request.
	calls []string
	// fail answers requests of that method with the status and text.
	fail map[string]failure
	// lose does what a request of that method asks and then drops the
	// connection without an answer.
	lose map[string]bool
	// onPut runs before a PUT is answered.
	onPut func()
}

type failure struct {
	status int
	text   string
}

const (
	fakeAccountID     = "operator-account"
	fakeAccountSecret = "operator-account-secret"
	fakeToken         = "the-token"
)

// newFakeKeycloak serves HTTPS, asking for a client certificate that clientCA
// issued if one is given.
func newFakeKeycloak(clientCA *x509.Certificate) *fakeKeycloak {
	f := &fakeKeycloak{clients: map[string]map[string]any{}, fail: map[string]failure{},
		lose: map[string]bool{}}
	f.server = httptest.NewUnstartedServer(http.HandlerFunc(f.serve))
	f.server.Config.ErrorLog = log.New(io.Discard, "", 0)
	if clientCA != nil {
		pool := x509.NewCertPool()
		pool.AddCert(clientCA)
		f.server.TLS = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool}
	}
	f.server.StartTLS()
	return f
}

func (f *fakeKeycloak) certificate() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.server.Certificate().Raw})
}

// dial reaches the fake under the address of the Keycloak's Service.
func (f *fakeKeycloak) dial(ctx context.Context, network, _ string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, network, f.server.Listener.Addr().String())
}

func (f *fakeKeycloak) serve(w http.ResponseWriter, req *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, req.Method+" "+req.URL.Path)
	if f.lose[req.Method] && !strings.HasSuffix(req.URL.Path, "/token") {
		w = httptest.NewRecorder()
		defer func() { panic(http.ErrAbortHandler) }()
	}
	answer := func(status int, body any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
	if failing, ok := f.fail[req.Method]; ok {
		w.WriteHeader(failing.status)
		_, _ = io.WriteString(w, failing.text)
		return
	}
	if strings.HasSuffix(req.URL.Path, "/realms/master/protocol/openid-connect/token") {
		if req.PostFormValue("client_id") != fakeAccountID || req.PostFormValue("client_secret") != fakeAccountSecret ||
			req.PostFormValue("grant_type") != "client_credentials" {
			answer(http.StatusUnauthorized, refusal("unauthorized_client"))
			return
		}
		answer(http.StatusOK, map[string]string{"access_token": fakeToken})
		return
	}
	if req.Header.Get("Authorization") != "Bearer "+fakeToken {
		answer(http.StatusUnauthorized, refusal("no token"))
		return
	}
	_, path, _ := strings.Cut(req.URL.Path, "/admin/api/")
	parts := strings.Split(path, "/")
	switch {
	case req.Method == http.MethodGet && len(parts) == 4:
		client, ok := f.clients[parts[0]+"/"+parts[3]]
		if !ok {
			answer(http.StatusNotFound, refusal("Could not find client"))
			return
		}
		answer(http.StatusOK, client)
	case req.Method == http.MethodPut && len(parts) == 4:
		client := map[string]any{}
		if err := json.NewDecoder(req.Body).Decode(&client); err != nil || client["clientId"] != parts[3] {
			answer(http.StatusBadRequest, refusal("bad client"))
			return
		}
		if f.onPut != nil {
			f.onPut()
		}
		f.puts++
		f.store(parts[0], client)
		answer(http.StatusOK, client)
	case req.Method == http.MethodDelete && len(parts) == 4:
		key := parts[0] + "/" + parts[3]
		if _, ok := f.clients[key]; !ok {
			answer(http.StatusNotFound, refusal("Could not find client"))
			return
		}
		f.deletes++
		delete(f.clients, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		answer(http.StatusNotFound, refusal("no such path"))
	}
}

// store keeps the client under its identifier, or gives a new one.
func (f *fakeKeycloak) store(realm string, client map[string]any) {
	key := realm + "/" + fmt.Sprint(client["clientId"])
	if old, ok := f.clients[key]; ok {
		client["uuid"] = old["uuid"]
	} else {
		f.made++
		client["uuid"] = fmt.Sprintf("uuid-%d", f.made)
	}
	f.clients[key] = client
}

// do runs change while no request is served.
func (f *fakeKeycloak) do(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

// client returns a copy of the client in realm apps, or nil.
func (f *fakeKeycloak) client(id string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.clients["apps/"+id])
}

// refusal is the body Keycloak gives with an error answer.
func refusal(text string) map[string]string { return map[string]string{"error": text} }
