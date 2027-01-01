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

package adminapi

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hegel.dev/go/hegel"
)

// inJSON writes value inside a JSON string. A character with no need of an
// escape gets one where escaped says so, as a JSON writer is free to.
func inJSON(value string, escaped func() bool) string {
	var b strings.Builder
	for _, r := range value {
		switch {
		case r == '"' || r == '\\' || r == '/' && escaped():
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r <= 0xffff && escaped():
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// echoServer signs anyone in and then answers every request, or with atSignIn
// also the sign-in, with status and answer.
type echoServer struct {
	atSignIn bool
	status   int
	answer   []byte
}

func (s *echoServer) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if !s.atSignIn && strings.HasSuffix(req.URL.Path, "/token") {
		_, _ = io.WriteString(w, `{"access_token":"signed-in-token"}`)
		return
	}
	w.WriteHeader(s.status)
	_, _ = w.Write(s.answer)
}

// call signs in and does one operation, and returns its error.
func call(url, operation, id, account, secret, path string) error {
	ctx := context.Background()
	api, err := SignIn(ctx, Server{URL: url, Private: []string{path}}, id, account)
	if err != nil {
		return err
	}
	switch operation {
	case find:
		_, _, err = api.Find(ctx, "realm", "client")
	case put:
		_, err = api.Put(ctx, "realm", "client", []byte("{}"), secret)
	default:
		err = api.Delete(ctx, "realm", "client")
	}
	return err
}

// The operations of the API, each of which can be refused.
const (
	signIn = "sign in"
	find   = "find"
	put    = "put"
)

var operations = []string{signIn, find, put, "delete"}

// From the plan: no value derived from a secret is in a status or a log, and
// errors reach both. Whatever the server repeats of what was sent, as text or
// in JSON, the error holds none of the server's text.
func TestPropertyErrorsRepeatNoSecret(t *testing.T) {
	t.Parallel()
	echo := &echoServer{}
	server := httptest.NewServer(echo)
	defer server.Close()

	hegel.Test(t, func(ht *hegel.T) {
		text := hegel.Text().MinSize(1).MaxSize(40)
		id, account := hegel.Draw(ht, text), hegel.Draw(ht, text)
		secret, path := hegel.Draw(ht, text), hegel.Draw(ht, text)
		operation := hegel.Draw(ht, hegel.SampledFrom(operations))
		// What the request holds or its server could know.
		private := []string{id, account, path}
		if operation != signIn {
			private = append(private, "signed-in-token")
		}
		if operation == put {
			private = append(private, secret)
		}
		repeated := hegel.Draw(ht, hegel.SampledFrom(private))
		before := hegel.Draw(ht, hegel.SampledFrom([]string{"", "bad value ", "[1] "}))
		after := hegel.Draw(ht, hegel.SampledFrom([]string{"", " is too short"}))
		escaped := func() bool { return hegel.Draw(ht, hegel.Booleans()) }
		whole := inJSON(before+repeated+after, escaped)
		echo.atSignIn = operation == signIn
		echo.status = hegel.Draw(ht, hegel.SampledFrom([]int{400, 401, 403, 409, 500}))
		echo.answer = []byte(hegel.Draw(ht, hegel.SampledFrom([]string{
			before + repeated + after, `{"violations":["` + whole + `"]}`, `{"` + whole + `":1}`,
		})))

		err := call(server.URL, operation, id, account, secret, path)
		want := fmt.Sprintf("the server answered %d (its text is left out, as it repeats a private value)", echo.status)
		if err == nil || !strings.HasSuffix(err.Error(), want) {
			ht.Fatalf("%s with the answer %q gave the error %v", operation, echo.answer, err)
		}
	})
}

// From the plan: an error says what the server answered, if that repeats
// nothing private.
func TestPropertyErrorsShowAHarmlessAnswer(t *testing.T) {
	t.Parallel()
	echo := &echoServer{}
	server := httptest.NewServer(echo)
	defer server.Close()

	hegel.Test(t, func(ht *hegel.T) {
		// The private values are in capitals and the answer is not.
		private := hegel.Text().Alphabet("ABCDEFGH").MinSize(1).MaxSize(10)
		id, account := hegel.Draw(ht, private), hegel.Draw(ht, private)
		secret, path := hegel.Draw(ht, private), hegel.Draw(ht, private)
		operation := hegel.Draw(ht, hegel.SampledFrom(operations))
		echo.atSignIn = operation == signIn
		echo.status = hegel.Draw(ht, hegel.SampledFrom([]int{400, 401, 403, 409, 500}))
		echo.answer = []byte(`{"error":"` + hegel.Draw(ht, hegel.Text().Alphabet("abcdefgh ").MaxSize(100)) + `"}`)

		err := call(server.URL, operation, id, account, secret, path)
		want := fmt.Sprintf("the server answered %d: %s", echo.status, echo.answer)
		if err == nil || !strings.HasSuffix(err.Error(), want) {
			ht.Fatalf("%s gave the error %v, want %s", operation, err, want)
		}
	})
}

// From the plan: an error says what the server answered.
func TestErrorShowsAnAnswerWithNothingPrivate(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"unauthorized_client"}`)
	}))
	defer server.Close()

	_, err := SignIn(context.Background(), Server{URL: server.URL}, "operator", "s3cret")
	want := `could not sign in: the server answered 401: {"error":"unauthorized_client"}`
	if err == nil || err.Error() != want {
		t.Fatalf("error %v, want %s", err, want)
	}
}

// The credentials go to no address but the server's own.
func TestRedirectIsNotFollowed(t *testing.T) {
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the redirect was followed")
	}))
	defer elsewhere.Close()
	server := httptest.NewServer(http.RedirectHandler(elsewhere.URL, http.StatusTemporaryRedirect))
	defer server.Close()

	_, err := SignIn(context.Background(), Server{URL: server.URL}, "operator", "s3cret")
	if err == nil || !strings.Contains(err.Error(), "answered 307") {
		t.Fatalf("error %v, want the 307", err)
	}
}

// From the plan: a client that exists is written only if the resource owns it or
// takes it over, so an answer that names no client is no sign that there is none.
func TestFoundClientWithoutAnIdentifierIsAnError(t *testing.T) {
	echo := &echoServer{status: http.StatusOK, answer: []byte(`{"clientId":"client"}`)}
	server := httptest.NewServer(echo)
	defer server.Close()
	api, err := SignIn(context.Background(), Server{URL: server.URL}, "operator", "s3cret")
	if err != nil {
		t.Fatal(err)
	}

	uuid, _, err := api.Find(context.Background(), "realm", "client")
	want := "could not look up the client: the server's answer has no uuid"
	if err == nil || err.Error() != want {
		t.Fatalf("uuid %q and error %v, want %s", uuid, err, want)
	}
}
