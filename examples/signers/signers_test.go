// Package signers checks the example scripts against a server that verifies
// their signatures and encryption with Go's crypto. It skips when jq,
// openssl or xxd isn't installed.
package signers

import (
	"bytes"
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/synthlike/growl/internal/hurl"
	"github.com/synthlike/growl/internal/signer"
)

func needTools(t *testing.T) {
	for _, tool := range []string{"jq", "openssl", "xxd"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
}

// stringToSign is what the signing examples sign.
func stringToSign(r *http.Request, body []byte) string {
	h := sha256.Sum256(body)
	return r.Method + "\n" + r.URL.RequestURI() + "\n" + r.Header.Get("X-Timestamp") + "\n" + hex.EncodeToString(h[:])
}

// run runs src with a Command for script as signer or encrypter.
func run(t *testing.T, src, script string, encrypt bool) string {
	t.Helper()
	abs, err := filepath.Abs(script)
	if err != nil {
		t.Fatal(err)
	}
	var out, stderr strings.Builder
	c := &signer.Command{Cmd: abs, File: "t.hurl", Stderr: &stderr}
	r := &hurl.Runner{Client: hurl.NewClient(0), Out: &out, Lookup: func(string) (string, bool) { return "", false }}
	if encrypt {
		r.Encrypter = c
	} else {
		r.Signer = c
	}
	es, err := hurl.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		if err := r.Run(context.Background(), e); err != nil {
			t.Fatalf("%v\nstderr: %s\noutput:\n%s", err, stderr.String(), out.String())
		}
	}
	return out.String()
}

// requests posts a JSON body with a query, then gets with no body.
func requests(url string) string {
	return "POST " + url + "/orders?dry=true\n{\"sku\": \"w\", \"note\": \"é\"}\nHTTP 200\n\nGET " + url + "/\nHTTP 200\n"
}

func TestHMAC(t *testing.T) {
	needTools(t)
	secret := "s3cret"
	t.Setenv("HMAC_SECRET", secret)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(stringToSign(r, body)))
		if r.Header.Get("X-Signature") != base64.StdEncoding.EncodeToString(mac.Sum(nil)) {
			http.Error(w, "bad signature", http.StatusUnauthorized)
		}
	}))
	defer srv.Close()
	run(t, requests(srv.URL), "hmac-sha256.sh", false)
}

func TestRSA(t *testing.T) {
	needTools(t)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemFile := filepath.Join(t.TempDir(), "client.pem")
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	os.WriteFile(pemFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600)
	t.Setenv("RSA_PRIVATE_KEY", pemFile)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sig, _ := base64.StdEncoding.DecodeString(r.Header.Get("X-Signature"))
		h := sha256.Sum256([]byte(stringToSign(r, body)))
		if rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, h[:], sig) != nil {
			http.Error(w, "bad signature", http.StatusUnauthorized)
		}
	}))
	defer srv.Close()
	run(t, requests(srv.URL), "rsa-sha256.sh", false)
}

func TestAESRSA(t *testing.T) {
	needTools(t)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pubFile := filepath.Join(t.TempDir(), "server.pub")
	der, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	os.WriteFile(pubFile, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0o600)
	t.Setenv("SERVER_PUBLIC_KEY", pubFile)

	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/plain" {
			io.WriteString(w, `{"plain": true}`)
			return
		}
		wrapped, _ := base64.StdEncoding.DecodeString(r.Header.Get("X-Encrypted-Key"))
		aesKey, err := rsa.DecryptOAEP(sha256.New(), nil, key, wrapped, nil)
		if err != nil {
			http.Error(w, "bad key: "+err.Error(), http.StatusBadRequest)
			return
		}
		iv, _ := base64.StdEncoding.DecodeString(r.Header.Get("X-IV"))
		b, _ := io.ReadAll(r.Body)
		sealed, _ := base64.StdEncoding.DecodeString(string(b))
		plain, err := cbc(aesKey, iv, sealed, false)
		if err != nil {
			http.Error(w, "bad body: "+err.Error(), http.StatusBadRequest)
			return
		}
		got = string(plain)
		// Answer with the same key and a new IV.
		iv2 := make([]byte, 16)
		rand.Read(iv2)
		out, _ := cbc(aesKey, iv2, fmt.Appendf(nil, `{"echo": %q}`, got), true)
		w.Header().Set("X-IV", base64.StdEncoding.EncodeToString(iv2))
		w.Header().Set("Content-Type", "text/plain")
		io.WriteString(w, base64.StdEncoding.EncodeToString(out))
	}))
	defer srv.Close()

	out := run(t, "POST "+srv.URL+"/orders\n{\"sku\": \"w\"}\nHTTP 200\nContent-Type: text/plain\n[Asserts]\njsonpath \"$.echo\" == \"{\\\"sku\\\": \\\"w\\\"}\"\n\n"+
		"GET "+srv.URL+"/plain\nHTTP 200\n[Asserts]\njsonpath \"$.plain\" == true\n", "aes-rsa.sh", true)
	if got != `{"sku": "w"}` {
		t.Errorf("server decrypted %q", got)
	}
	// Both requests are encrypted; only the first response is.
	if strings.Count(out, "# encrypted by ") != 2 || strings.Count(out, "# body decrypted by ") != 1 {
		t.Errorf("output doesn't say what happened:\n%s", out)
	}
}

// cbc encrypts or decrypts with AES-CBC and PKCS#7 padding, as openssl enc.
func cbc(key, iv, data []byte, encrypt bool) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	if len(iv) != aes.BlockSize {
		return nil, fmt.Errorf("IV is %d bytes", len(iv))
	}
	if encrypt {
		n := aes.BlockSize - len(data)%aes.BlockSize
		data = append(bytes.Clone(data), bytes.Repeat([]byte{byte(n)}, n)...)
		out := make([]byte, len(data))
		cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, data)
		return out, nil
	}
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("%d bytes isn't whole blocks", len(data))
	}
	out := make([]byte, len(data))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, data)
	n := int(out[len(out)-1])
	if n == 0 || n > aes.BlockSize {
		return nil, fmt.Errorf("bad padding")
	}
	return out[:len(out)-n], nil
}
