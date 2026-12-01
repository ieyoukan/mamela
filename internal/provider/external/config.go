package external

import (
	"io"
	"log"
	"maps"
	"slices"

	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"

	"github.com/BurntSushi/toml"

	"github.com/ieyoukan/mamela/internal/provider/host"
	"github.com/ieyoukan/mamela/provider/protocol"
)

// Config says, for each provider, where its API is and how Mamela authenticates to it
// (mamela.providers.toml). It belongs to the user, not to the provider: the provider never sees
// the URL or the credentials.
//
//	[provider.kv-example]
//	api_url    = "https://kv.example.com/api"
//	token_file = "~/.config/kv/token"   # sent as "Authorization: Bearer <token>"
//	catalog    = "kv-catalog.json"      # the API's catalog: the effect of each call
//
//	[provider.pve-vm]
//	api_url         = "https://pve.example:8006/api2/json"
//	auth            = "proxmox"          # "Authorization: PVEAPIToken=<token_id>=<token>"
//	token_id        = "mamela@pve!lab"
//	token_file      = "~/.config/mamela/pve-token"
//	tls_fingerprint = "AA:BB:..."        # pin the server certificate (SHA-256)
//	catalog         = "pome:proxmox"     # a catalog the provider's Pome ships (ADR 0008)
//	program_sha256  = "..."              # the provider's program that may run with this API (ADR 0015)
//	catalog_sha256  = "..."              # the catalog the Pome ships, as reviewed (ADR 0015)
//
// A declaration's tree chooses the Pomes it imports, and so a provider's program and the catalog a
// "pome:<name>" names. The pins (`mamela provider pin` prints them) make the operator the one who
// chooses; strict_pins = true refuses a provider without them.
type Config struct {
	Provider map[string]APIConfig `toml:"provider"`
	// StrictPins refuses a provider that is not pinned (MAM-PRV-0010), instead of running it with a
	// warning as before pins existed.
	StrictPins bool `toml:"strict_pins,omitempty"`
	// TrustedPomes are the Pomes the operator trusts with a root capability (ADR 0018), by source
	// path: the content hash Pome.lock gives the trusted version ("h1:...").
	TrustedPomes map[string]string `toml:"trusted_pomes,omitempty"`
	dir          string
	// shipped are the catalogs each provider's Pome ships (ADR 0008), by provider and name:
	// catalog = "pome:<name>" names one.
	shipped map[string]map[string][]byte
}

// withShipped is the configuration with the catalogs a provider's Pome ships.
func (c Config) withShipped(provider string, catalogs map[string][]byte) Config {
	c.shipped = map[string]map[string][]byte{provider: catalogs}
	return c
}

// APIConfig is one provider's API.
type APIConfig struct {
	APIURL    string `toml:"api_url"`
	TokenFile string `toml:"token_file"`
	Catalog   string `toml:"catalog"`
	// ProgramSHA256 pins the provider's program: the sha256 (hex) of its provider.wasm. A program
	// that is not this one does not start (MAM-PRV-0009). It belongs to the provider's section.
	ProgramSHA256 string `toml:"program_sha256,omitempty"`
	// CatalogSHA256 pins the catalog the Pome ships that Catalog names ("pome:<name>"): its sha256
	// (hex), as `mamela provider catalog` prints it. A different catalog does not start.
	CatalogSHA256 string `toml:"catalog_sha256,omitempty"`
	// Auth is how the token is sent: "bearer" (the default), "proxmox" (with TokenID), or
	// "aws-sigv4" (TokenID is the access key ID, the token file holds the secret access key; each
	// request is signed for Region and Service).
	Auth    string `toml:"auth"`
	TokenID string `toml:"token_id"`
	Region  string `toml:"region"`
	Service string `toml:"service"`
	// Profile is, for aws-sigv4, an AWS profile whose credentials (temporary ones too, with their
	// session token) are read from the shared credentials file for each request, instead of
	// TokenID and TokenFile (ADR 0007). The approval's scope names the profile, not the key.
	Profile string `toml:"profile"`
	// TLSFingerprint pins the server certificate's SHA-256 ("AA:BB:..."), for an API with a
	// self-signed certificate. Otherwise the system's CAs verify it.
	TLSFingerprint string `toml:"tls_fingerprint"`
	// GuardTokenID and GuardTokenFile are the credentials of the provider's safety check (ADR
	// 0006): read-only, and able to see beyond what the provider may change (Proxmox: PVEAuditor
	// on /, to check that nothing outside the boundary changed). Empty: the token above.
	GuardTokenID   string `toml:"guard_token_id"`
	GuardTokenFile string `toml:"guard_token_file"`
	// Guard is the guard's settings, passed to the provider as they are (no secrets here).
	Guard map[string]any `toml:"guard"`
	// APIs are the endpoints of a provider that uses several APIs ([provider.aws.apis.ecs]), by the
	// names of its manifest (ADR 0007). Each takes what it does not set (auth, profile, region,
	// credentials, guard credentials) from the provider's section, which then has no api_url.
	APIs map[string]APIConfig `toml:"apis"`
}

// inherit fills what an API's section leaves unset from the provider's section.
func (a APIConfig) inherit(sub APIConfig) APIConfig {
	for _, f := range []struct{ to, from *string }{
		{&sub.Auth, &a.Auth}, {&sub.TokenID, &a.TokenID}, {&sub.TokenFile, &a.TokenFile}, {&sub.Profile, &a.Profile},
		{&sub.Region, &a.Region}, {&sub.Service, &a.Service}, {&sub.TLSFingerprint, &a.TLSFingerprint},
		{&sub.GuardTokenID, &a.GuardTokenID}, {&sub.GuardTokenFile, &a.GuardTokenFile},
	} {
		if *f.to == "" {
			*f.to = *f.from
		}
	}
	return sub
}

// undecoded are the keys of the file that the configuration has no place for. A provider's guard
// settings are passed to it as they are (a map of anything), so nothing under them is unknown here:
// the toml decoder reports the keys of an array of tables in them ([[provider.proxmox.guard.named]])
// as undecoded although their values are in the map. The provider checks its settings itself.
func undecoded(md toml.MetaData) []toml.Key {
	var un []toml.Key
	for _, k := range md.Undecoded() {
		if len(k) > 3 && k[0] == "provider" && k[2] == "guard" {
			continue
		}
		un = append(un, k)
	}
	return un
}

// LoadConfig reads the configuration. A missing file configures nothing.
func LoadConfig(path string) (Config, error) {
	c := Config{dir: filepath.Dir(path)}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	md, err := toml.Decode(string(data), &c)
	if err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	if un := undecoded(md); len(un) > 0 {
		return c, fmt.Errorf("%s: unknown keys %v", path, un)
	}
	for name, a := range c.Provider {
		if len(a.APIs) == 0 {
			if err := checkAPI(a); err != nil {
				return c, fmt.Errorf("%s: provider %s: %w", path, name, err)
			}
			continue
		}
		if a.APIURL != "" || a.Catalog != "" || a.CatalogSHA256 != "" {
			return c, fmt.Errorf("%s: provider %s: with apis, api_url, catalog and catalog_sha256 belong to each api's section", path, name)
		}
		for api, sub := range a.APIs {
			if len(sub.APIs) > 0 || sub.Guard != nil {
				return c, fmt.Errorf("%s: provider %s api %s: apis and guard belong to the provider's section", path, name, api)
			}
			if err := checkAPI(a.inherit(sub)); err != nil {
				return c, fmt.Errorf("%s: provider %s api %s: %w", path, name, api, err)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(c.Provider)) {
		if err := c.checkPinSettings(path, name); err != nil {
			return c, err
		}
	}
	for src, h := range c.TrustedPomes {
		if !strings.HasPrefix(h, "h1:") || len(h) <= len("h1:") {
			return Config{}, fmt.Errorf("%s: [trusted_pomes] %q = %q is not a content hash of Pome.lock (\"h1:...\", as `mamela provider pin` prints it)", path, src, h)
		}
	}
	return c, nil
}

// checkAPI checks one API's settings.
func checkAPI(a APIConfig) error {
	{
		if err := host.CheckBase(a.APIURL); err != nil {
			return err
		}
		switch {
		case a.Auth != "" && a.Auth != "bearer" && a.Auth != "proxmox" && a.Auth != "aws-sigv4":
			return fmt.Errorf("auth %q (bearer, proxmox or aws-sigv4)", a.Auth)
		case a.Auth == "proxmox" && (a.TokenID == "" || a.TokenFile == ""):
			return errors.New("auth proxmox needs token_id and token_file")
		case a.Auth == "aws-sigv4" && ((a.TokenID == "" || a.TokenFile == "") == (a.Profile == "") || a.Region == "" || a.Service == ""):
			return errors.New("auth aws-sigv4 needs region, service, and either profile or token_id (the access key ID) and token_file (the secret)")
		case a.Auth != "aws-sigv4" && a.Profile != "":
			return errors.New("profile is for auth aws-sigv4")
		case a.Auth != "aws-sigv4" && (a.Region != "" || a.Service != ""):
			return errors.New("region and service are for auth aws-sigv4")
		case a.GuardTokenID != "" && a.GuardTokenFile == "":
			return errors.New("guard_token_id without guard_token_file")
		}
		if a.TLSFingerprint != "" {
			if _, err := fingerprint(a.TLSFingerprint); err != nil {
				return err
			}
		}
	}
	return nil
}

// api returns the upstream and the catalog of a provider with one API, and the endpoint's
// identity (a digest of the URL, the credential and the catalog); nil upstream when it is not
// configured.
func (c Config) api(name string) (host.Upstream, protocol.Catalog, string, error) {
	a, ok := c.Provider[name]
	if !ok {
		return nil, protocol.Catalog{}, "", nil
	}
	return c.apiWith(name, a)
}

// apis returns a provider's endpoints, by API name ("" for a provider with one API), with their
// guard upstreams, and the identity of them all.
func (c Config) apis(name string) (map[string]host.API, string, error) {
	a, ok := c.Provider[name]
	if !ok {
		return nil, "", nil
	}
	one := func(cfg APIConfig) (host.API, string, error) {
		up, cat, id, err := c.apiWith(name, cfg)
		if err != nil {
			return host.API{}, "", err
		}
		ep := host.API{Catalog: cat, Upstream: up}
		if cfg.GuardTokenFile != "" {
			g := cfg
			g.TokenID, g.TokenFile, g.Profile = cfg.GuardTokenID, cfg.GuardTokenFile, ""
			if ep.GuardUpstream, _, _, err = c.apiWith(name, g); err != nil {
				return host.API{}, "", err
			}
		}
		return ep, id, nil
	}
	if len(a.APIs) == 0 {
		ep, id, err := one(a)
		return map[string]host.API{"": ep}, id, err
	}
	out := map[string]host.API{}
	var ids []string
	for _, api := range slices.Sorted(maps.Keys(a.APIs)) {
		ep, id, err := one(a.inherit(a.APIs[api]))
		if err != nil {
			return nil, "", fmt.Errorf("api %s: %w", api, err)
		}
		out[api] = ep
		ids = append(ids, api+"="+id)
	}
	sum := sha256.Sum256([]byte(strings.Join(ids, "\n")))
	return out, "sha256:" + hex.EncodeToString(sum[:]), nil
}

// ScriptInput is what a provider's scripts are written from (protocol.ScriptParams): the guard's
// settings and the credentials' IDs and secret files, never a secret.
func (c Config) ScriptInput(name string) ([]byte, protocol.ScriptCredentials, error) {
	a := c.Provider[name]
	var settings []byte
	if a.Guard != nil {
		var err error
		if settings, err = json.Marshal(a.Guard, json.Deterministic(true)); err != nil {
			return nil, protocol.ScriptCredentials{}, err
		}
	}
	return settings, protocol.ScriptCredentials{TokenID: a.TokenID, TokenFile: a.TokenFile, GuardTokenID: a.GuardTokenID, GuardTokenFile: a.GuardTokenFile}, nil
}

// guard returns the upstream of a provider's guard (its own credentials, or nil for the API's)
// and its settings as JSON.
func (c Config) guard(name string) (host.Upstream, []byte, error) {
	a, ok := c.Provider[name]
	if !ok {
		return nil, nil, nil
	}
	settings, err := json.Marshal(a.Guard, json.Deterministic(true))
	if err != nil || a.Guard == nil {
		settings = nil
	}
	if a.GuardTokenFile == "" {
		return nil, settings, err
	}
	g := a
	g.TokenID, g.TokenFile = a.GuardTokenID, a.GuardTokenFile
	up, _, _, err := c.apiWith(name, g)
	return up, settings, err
}

func (c Config) apiWith(name string, a APIConfig) (host.Upstream, protocol.Catalog, string, error) {
	catalog, err := c.catalog(name, a.Catalog)
	if err != nil {
		return nil, catalog, "", err
	}
	var token string
	if a.TokenFile != "" {
		path := c.resolve(a.TokenFile)
		if fi, err := os.Stat(path); err == nil && fi.Mode().Perm()&0o077 != 0 {
			return nil, catalog, "", fmt.Errorf("provider %s: token file %s is readable by group or others (mode %v); run: chmod 600 %s", name, path, fi.Mode().Perm(), path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, catalog, "", fmt.Errorf("provider %s: token: %w", name, err)
		}
		token = strings.TrimSpace(string(data))
	}
	client := &http.Client{Timeout: 2 * time.Minute}
	if a.TLSFingerprint != "" {
		want, _ := fingerprint(a.TLSFingerprint)
		client.Transport = &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12,
			// The chain is not verified against a CA; the leaf certificate must match the pin.
			InsecureSkipVerify: true,
			VerifyConnection: func(cs tls.ConnectionState) error {
				if len(cs.PeerCertificates) == 0 {
					return errors.New("the server sent no certificate")
				}
				if got := sha256.Sum256(cs.PeerCertificates[0].Raw); hex.EncodeToString(got[:]) != want {
					return host.ErrCertificatePin
				}
				return nil
			}}}
	}
	authorization := ""
	switch {
	case token == "":
	case a.Auth == "proxmox":
		authorization = "PVEAPIToken=" + a.TokenID + "=" + token
	default:
		authorization = "Bearer " + token
	}
	up := host.HTTP{Base: strings.TrimRight(a.APIURL, "/"), Client: client,
		Authorize: func(r *http.Request) error {
			if authorization != "" {
				r.Header.Set("Authorization", authorization)
			}
			return nil
		},
		// What goes wrong with a request says where the API is: that is for the operator's log. The
		// errors that reach plans and pull requests say only what kind of failure it was.
		Detail: func(err error) { log.Printf("mamela: provider %s: a request to the API failed: %v", name, err) }}
	credential := a.Auth + "\x00" + a.TokenID + "\x00" + token
	switch {
	case a.Auth == "aws-sigv4" && a.Profile != "":
		up.Authorize = SigV4Profile(a.Profile, a.Region, a.Service, time.Now)
		credential = a.Auth + "\x00profile\x00" + a.Profile
	case a.Auth == "aws-sigv4":
		up.Authorize = SigV4(a.TokenID, token, a.Region, a.Service, time.Now)
	}
	return up, catalog, endpointID(up.Base, credential+"\x00"+strings.ToLower(a.TLSFingerprint)+"\x00"+a.Region+"\x00"+a.Service, catalog), nil
}

// SigV4 signs each request with AWS Signature Version 4 (the AWS SDK's signer), over its body.
func SigV4(accessKeyID, secret, region, service string, now func() time.Time) func(*http.Request) error {
	creds := aws.Credentials{AccessKeyID: accessKeyID, SecretAccessKey: secret}
	return sigV4(func() (aws.Credentials, error) { return creds, nil }, region, service, now)
}

// SigV4Profile signs with the credentials of an AWS profile in the shared credentials file
// ($AWS_SHARED_CREDENTIALS_FILE, else ~/.aws/credentials), read for each request: temporary
// credentials (a role's, with a session token) that a person renews are used as they are renewed.
// A profile without credentials there sends nothing.
func SigV4Profile(profile, region, service string, now func() time.Time) func(*http.Request) error {
	return sigV4(func() (aws.Credentials, error) { return ProfileCredentials(profile) }, region, service, now)
}

// ProfileCredentials reads a profile's keys (and session token) from the shared credentials file.
func ProfileCredentials(profile string) (aws.Credentials, error) {
	path := os.Getenv("AWS_SHARED_CREDENTIALS_FILE")
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return aws.Credentials{}, err
		}
		path = filepath.Join(home, ".aws", "credentials")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return aws.Credentials{}, fmt.Errorf("AWS profile %s: %w", profile, err)
	}
	var creds aws.Credentials
	section := ""
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		if section != profile {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "aws_access_key_id":
			creds.AccessKeyID = strings.TrimSpace(v)
		case "aws_secret_access_key":
			creds.SecretAccessKey = strings.TrimSpace(v)
		case "aws_session_token":
			creds.SessionToken = strings.TrimSpace(v)
		}
	}
	if creds.AccessKeyID == "" || creds.SecretAccessKey == "" {
		return aws.Credentials{}, fmt.Errorf("AWS profile %s has no aws_access_key_id and aws_secret_access_key in %s (renew its credentials)", profile, path)
	}
	return creds, nil
}

func sigV4(credentials func() (aws.Credentials, error), region, service string, now func() time.Time) func(*http.Request) error {
	signer := v4.NewSigner()
	return func(r *http.Request) error {
		creds, err := credentials()
		if err != nil {
			return err
		}
		body := []byte{}
		if r.GetBody != nil {
			rc, err := r.GetBody()
			if err != nil {
				return err
			}
			if body, err = io.ReadAll(rc); err != nil {
				return err
			}
			rc.Close()
		} else if r.Body != nil && r.Body != http.NoBody {
			return errors.New("aws-sigv4: the request body cannot be read twice to sign it")
		}
		sum := sha256.Sum256(body)
		return signer.SignHTTP(r.Context(), creds, r, hex.EncodeToString(sum[:]), service, region, now().UTC())
	}
}

// fingerprint parses "AA:BB:..." (32 bytes) into lowercase hex.
func fingerprint(s string) (string, error) {
	h := strings.ToLower(strings.ReplaceAll(s, ":", ""))
	if b, err := hex.DecodeString(h); err != nil || len(b) != sha256.Size {
		return "", fmt.Errorf("tls_fingerprint %q is not a SHA-256 fingerprint", s)
	}
	return h, nil
}

// endpointID identifies an API endpoint: the URL, the credential and the catalog. The credential
// enters only as a digest; a different account or token is a different endpoint.
func endpointID(base, token string, catalog protocol.Catalog) string {
	cred := ""
	if token != "" {
		sum := sha256.Sum256([]byte("mamela-credential\x00" + token))
		cred = "sha256:" + hex.EncodeToString(sum[:])
	}
	data, _ := json.Marshal(struct {
		URL        string           `json:"url"`
		Credential string           `json:"credential"`
		Catalog    protocol.Catalog `json:"catalog"`
	}{base, cred, catalog}, json.Deterministic(true))
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (c Config) resolve(p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(c.dir, p)
}

// catalog reads the catalog an API's section names (ADR 0008): "pome:<name>", one the provider's
// Pome ships (its mamela-provider.toml lists them), or a file of the operator's own. None: every
// call is unclassified.
func (c Config) catalog(provider, ref string) (protocol.Catalog, error) {
	var data []byte
	switch {
	case ref == "":
		return protocol.Catalog{}, nil
	case strings.HasPrefix(ref, "builtin:"):
		return protocol.Catalog{}, fmt.Errorf("provider %s: catalog %q: Mamela ships no catalogs since ADR 0008; name one the provider's Pome ships "+
			"(catalog = \"pome:<name>\"; mamela provider catalog <pome-dir> lists them) or a file of your own", provider, ref)
	case strings.HasPrefix(ref, "pome:"):
		name := strings.TrimPrefix(ref, "pome:")
		shipped := c.shipped[provider]
		var ok bool
		if data, ok = shipped[name]; !ok {
			return protocol.Catalog{}, fmt.Errorf("provider %s: its Pome ships no catalog %q (it ships: %s)", provider, name,
				orNone(strings.Join(slices.Sorted(maps.Keys(shipped)), ", ")))
		}
	default:
		var err error
		if data, err = os.ReadFile(c.resolve(ref)); err != nil {
			return protocol.Catalog{}, fmt.Errorf("provider %s: catalog: %w", provider, err)
		}
	}
	cat, err := protocol.DecodeCatalog(data)
	if err != nil {
		return cat, fmt.Errorf("provider %s: catalog %s: %w", provider, ref, err)
	}
	return cat, nil
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
