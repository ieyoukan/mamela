package pin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
)

// A release's asset on GitHub has a digest GitHub computed when it was uploaded (the REST API's
// "digest": "sha256:<hex>", for assets uploaded since mid-2025), and a release often has a checksum
// file its publisher wrote (sha256sum-amd64.txt, SHA256SUMS, checksums.txt). When both list the
// asset and agree, mamela pin writes that sha256 without downloading the asset: a download would
// only be compared with them. Otherwise it downloads the asset and compares it with whichever of
// them there is, so that a download changed on the way, or by a mirror, is not pinned.
//
// Both are on the same release, so whoever can write to the release (the publisher, or someone who
// took its account) can replace the asset and the checksum file together: neither this nor a
// download defends against that. What the agreement catches is a wrong value, an asset replaced
// without its checksum file, and a download changed on the way. Against a release that was taken
// over, only a signature or provenance checked against a key from elsewhere would help.

// maxGitHubReply bounds an answer of GitHub's API.
const maxGitHubReply = 8 << 20

// maxAssetPages bounds the pages of a release's assets read (100 each).
const maxAssetPages = 10

// githubAsset splits a release download URL, https://<host>/<owner>/<repo>/releases/download/<tag>/<asset>.
func (p *Pinner) githubAsset(raw string) (owner, repo, tag, asset string, ok bool) {
	host := p.GitHubHost
	if host == "" {
		host = "github.com"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != host || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return "", "", "", "", false
	}
	segs := strings.Split(u.EscapedPath(), "/")
	if len(segs) != 7 || segs[0] != "" || segs[3] != "releases" || segs[4] != "download" {
		return "", "", "", "", false
	}
	var parts [4]string
	for i, s := range []string{segs[1], segs[2], segs[5], segs[6]} {
		v, err := url.PathUnescape(s)
		if err != nil || v == "" {
			return "", "", "", "", false
		}
		parts[i] = v
	}
	return parts[0], parts[1], parts[2], parts[3], true
}

type githubAssetReply struct {
	Name   string  `json:"name"`
	Digest *string `json:"digest"`
}

type githubRelease struct {
	ID     int64              `json:"id"`
	Assets []githubAssetReply `json:"assets"`
}

// release is what GitHub's API says of the release of a download URL that is a release's asset.
type release struct {
	url                     string // the download URL
	owner, repo, tag, asset string
	rel                     githubRelease
	found                   *githubAssetReply
}

// lookup asks GitHub's API for the release of u when u is a GitHub release's asset (nil when it is
// not one).
func (p *Pinner) lookup(ctx context.Context, c *http.Client, u string) (*release, error) {
	owner, repo, tag, asset, ok := p.githubAsset(u)
	if !ok {
		return nil, nil
	}
	api := strings.TrimSuffix(p.GitHubAPI, "/")
	if api == "" {
		api = "https://api.github.com"
	}
	base := api + "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo) + "/releases"
	r := &release{url: u, owner: owner, repo: repo, tag: tag, asset: asset}
	if err := p.getJSON(ctx, c, base+"/tags/"+url.PathEscape(tag), &r.rel); err != nil {
		return nil, &Error{Code: CodeGitHubUnavailable,
			Message: fmt.Sprintf("GitHub's API did not say what the asset %s of the release %s of %s/%s is: %v", asset, tag, owner, repo, err),
			Hint:    "GitHub answers 60 requests an hour to a machine without a token: wait and run mamela pin again; check that the release exists"}
	}
	r.found = find(r.rel.Assets, asset)
	for page := 1; r.found == nil && len(r.rel.Assets) >= 100*page && page < maxAssetPages; page++ {
		var more []githubAssetReply
		if err := p.getJSON(ctx, c, fmt.Sprintf("%s/%d/assets?per_page=100&page=%d", base, r.rel.ID, page+1), &more); err != nil {
			return nil, &Error{Code: CodeGitHubUnavailable,
				Message: fmt.Sprintf("GitHub's API did not list the assets of the release %s of %s/%s: %v", tag, owner, repo, err),
				Hint:    "wait and run mamela pin again"}
		}
		r.rel.Assets = append(r.rel.Assets, more...)
		r.found = find(more, asset)
	}
	if r.found == nil {
		return nil, &Error{Code: CodeGitHubMismatch,
			Message: fmt.Sprintf("the release %s of %s/%s on GitHub lists no asset %s (%s)", tag, owner, repo, asset, u),
			Hint:    "check the URL: a release's download is one of the assets the release lists"}
	}
	return r, nil
}

// published is the sha256 a release says its asset has, from two sources: the digest GitHub computed
// when the asset was uploaded, and the release's checksum file, which its publisher wrote when they
// built it. Replacing the asset alone changes the first and not the second; a download changed on
// the way matches neither. Both are on the same release, so someone who can write to the release can
// change both (see above).
type published struct {
	digest    string // "": GitHub lists none (an asset uploaded before 2025)
	file, sum string // the checksum file that lists the asset, and its sha256 there ("": none does)
	what      string // the release, for messages
}

// both says whether the two sources say the same sha256 (published.agree has checked they do not
// differ).
func (pub published) both() bool { return pub.digest != "" && pub.sum != "" }

// published reads the sha256 the release r says its asset has (published), and checks that its
// sources agree.
func (p *Pinner) published(ctx context.Context, c *http.Client, r *release) (published, error) {
	pub := published{what: fmt.Sprintf("the asset %s of the release %s of %s/%s", r.asset, r.tag, r.owner, r.repo)}
	if d := r.found.Digest; d != nil && strings.HasPrefix(*d, "sha256:") && isHex64(strings.TrimPrefix(*d, "sha256:")) {
		pub.digest = strings.ToLower(strings.TrimPrefix(*d, "sha256:"))
	}
	read := 0
	for _, a := range r.rel.Assets {
		if !isChecksumFile(a.Name) || a.Name == r.asset {
			continue
		}
		if read == maxChecksumFiles {
			break
		}
		read++
		u := r.url[:strings.LastIndex(r.url, "/")+1] + url.PathEscape(a.Name)
		data, err := p.getSmall(ctx, c, u)
		if err != nil {
			return pub, &Error{Code: CodeDownloadFailed,
				Message: fmt.Sprintf("the checksum file %s of the release %s of %s/%s: %v", a.Name, r.tag, r.owner, r.repo, err),
				Hint:    "check the network and the release, then run mamela pin again"}
		}
		sum, ok, conflict := checksumOf(data, r.asset)
		if conflict {
			return pub, &Error{Code: CodeGitHubMismatch,
				Message: fmt.Sprintf("the checksum file %s lists %s more than once, with different sha256", a.Name, r.asset),
				Hint:    "do not pin it: ask its publisher which one is right"}
		}
		if ok {
			pub.file, pub.sum = a.Name, sum
			break
		}
	}
	if pub.both() && pub.digest != pub.sum {
		return pub, &Error{Code: CodeGitHubMismatch,
			Message: fmt.Sprintf("GitHub lists sha256:%s for %s, and its checksum file %s lists sha256:%s",
				pub.digest, pub.what, pub.file, pub.sum),
			Hint: "do not pin it: the asset was replaced after its checksum file was written, or the file is wrong. Find out why with its publisher"}
	}
	return pub, nil
}

// compare compares sum, the sha256 of the download of u, with what the release says (pub). note
// says what was compared, for the person.
func (pub published) compare(u, sum string) (note string, err error) {
	for _, src := range []struct{ name, want string }{
		{"GitHub", pub.digest},
		{"its checksum file " + pub.file, pub.sum},
	} {
		if src.want != "" && src.want != sum {
			return "", &Error{Code: CodeGitHubMismatch,
				Message: fmt.Sprintf("the download of %s has sha256:%s, and %s lists sha256:%s for %s", u, sum, src.name, src.want, pub.what),
				Hint:    "do not pin it: the download was changed on the way or by a proxy. Run mamela pin again on another network, and find out why"}
		}
	}
	switch {
	case pub.both():
		return "; GitHub's release and its checksum file " + pub.file + " list the same sha256", nil
	case pub.digest != "":
		return "; GitHub's release lists the same sha256 (the release has no checksum file that lists it)", nil
	case pub.sum != "":
		return "; the release's checksum file " + pub.file + " lists the same sha256 (GitHub lists none for the asset)", nil
	}
	return "; GitHub lists no sha256 for the asset (an asset uploaded before 2025 has none), and no checksum file of the release lists it: compare it with what its publisher says", nil
}

// maxChecksumFiles bounds the checksum files of a release read for one asset.
const maxChecksumFiles = 8

// maxChecksumFile bounds the size of a checksum file.
const maxChecksumFile = 1 << 20

// isChecksumFile says whether a release's asset named name is a list of sha256 (sha256sum-amd64.txt,
// SHA256SUMS, checksums.txt), and not its signature or certificate.
func isChecksumFile(name string) bool {
	n := strings.ToLower(name)
	for _, s := range []string{".sig", ".asc", ".pem", ".crt", ".cert", ".bundle", ".sigstore", ".json", ".jsonl"} {
		if strings.HasSuffix(n, s) {
			return false
		}
	}
	return strings.Contains(n, "sha256sum") || strings.Contains(n, "checksum")
}

// checksumOf finds asset in a checksum file: lines of sha256sum ("<hex>  <name>", "<hex> *<name>",
// the name possibly with a directory) or of BSD's shasum ("SHA256 (<name>) = <hex>"). conflict: the
// file lists it twice, with different sha256.
func checksumOf(data []byte, asset string) (sum string, ok, conflict bool) {
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		var h, name string
		if rest, found := strings.CutPrefix(line, "SHA256 ("); found {
			n, hx, found := strings.Cut(rest, ") = ")
			if !found {
				continue
			}
			name, h = n, hx
		} else {
			hx, n, found := strings.Cut(line, " ")
			if !found {
				continue
			}
			name = strings.TrimPrefix(strings.TrimLeft(n, " "), "*")
			h = hx
		}
		if !isHex64(h) || path.Base(strings.TrimPrefix(name, "./")) != asset {
			continue
		}
		h = strings.ToLower(h)
		if ok && h != sum {
			return "", false, true
		}
		sum, ok = h, true
	}
	return sum, ok, false
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return false
		}
	}
	return true
}

// getSmall downloads u (a checksum file: at most maxChecksumFile bytes).
func (p *Pinner) getSmall(ctx context.Context, c *http.Client, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %s", req.URL.Redacted(), resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxChecksumFile+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxChecksumFile {
		return nil, fmt.Errorf("%s is more than %d bytes: not a checksum file", req.URL.Redacted(), maxChecksumFile)
	}
	return data, nil
}

func find(assets []githubAssetReply, name string) *githubAssetReply {
	for i := range assets {
		if assets[i].Name == name {
			return &assets[i]
		}
	}
	return nil
}

func (p *Pinner) getJSON(ctx context.Context, c *http.Client, u string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "mamela-pin")
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s", req.URL.Redacted(), resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxGitHubReply+1))
	if err != nil {
		return err
	}
	if len(data) > maxGitHubReply {
		return fmt.Errorf("%s answered more than %d bytes", req.URL.Redacted(), maxGitHubReply)
	}
	return json.Unmarshal(data, v)
}
