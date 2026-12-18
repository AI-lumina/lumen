package update

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
)

const (
	DefaultRepo    = "AI-lumina/lumen"
	maxChecksumLen = 1 << 20
)

var (
	githubAPIBase = "https://api.github.com"
	githubWebBase = "https://github.com"
)

// Release 描述一个已发布版本及其所有经过校验清单登记的资产。
type Release struct {
	Version string           `json:"version"` // 不含前缀 v，例如 "0.3.0"
	Tag     string           `json:"tag,omitempty"`
	Notes   string           `json:"notes"`
	URL     string           `json:"url"`
	Assets  map[string]Asset `json:"assets"`
}

// Asset 是单个可下载资产，强制携带 SHA-256。
type Asset struct {
	Name   string `json:"name,omitempty"`
	URL    string `json:"url"`
	API    string `json:"api,omitempty"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Repo 返回当前生效的 GitHub 仓库（优先读取 LUMEN_UPDATE_REPO）。
func Repo() string {
	if r := strings.Trim(strings.TrimSpace(os.Getenv("LUMEN_UPDATE_REPO")), "/"); r != "" {
		return r
	}
	return DefaultRepo
}

// Latest 查询最新版本：若设置了 LUMEN_UPDATE_FEED 则走自定义 JSON feed，否则查询 GitHub Releases。
func Latest(ctx context.Context) (*Release, error) {
	if feed := strings.TrimSpace(os.Getenv("LUMEN_UPDATE_FEED")); feed != "" {
		return latestFromFeed(ctx, feed)
	}
	return latestFromGitHub(ctx, Repo())
}

// SelectAsset 为指定平台选择最匹配的客户端资产（windows/amd64 优先兼容 release.sh 的 win64.zip，其次裸 exe）。
func (r *Release) SelectAsset(goos, goarch string) (Asset, bool) {
	if r == nil {
		return Asset{}, false
	}
	tag := strings.TrimSpace(r.Tag)
	if tag == "" {
		if v := NormalizeVersion(r.Version); v != "" {
			tag = "v" + v
		}
	}
	for _, name := range assetCandidates(tag, goos, goarch) {
		if a, ok := r.Assets[name]; ok {
			if a.Name == "" {
				a.Name = name
			}
			return a, true
		}
	}
	return Asset{}, false
}

// CurrentAsset 选择当前运行平台的客户端资产。
func (r *Release) CurrentAsset() (Asset, bool) {
	return r.SelectAsset(runtime.GOOS, runtime.GOARCH)
}

func assetCandidates(tag, goos, goarch string) []string {
	var out []string
	seen := map[string]struct{}{}
	add := func(name string) {
		if _, ok := seen[name]; ok {
			return
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}

	if goos == "windows" && goarch == "amd64" {
		if tag != "" {
			add("lumen-" + tag + "-win64.zip")
		}
		add("lumen-windows-amd64.exe")
	}
	if goos == "darwin" && tag != "" {
		add("lumen-" + tag + "-darwin-universal.zip")
	}
	if tag != "" {
		add(fmt.Sprintf("lumen-%s-%s-%s.zip", tag, goos, goarch))
	}
	bare := fmt.Sprintf("lumen-%s-%s", goos, goarch)
	if goos == "windows" {
		bare += ".exe"
	}
	add(bare)
	return out
}

// verify 校验 Release 元数据与资产完整性。
// 扩展点：未来可在此处接入可选的发布清单签名验签（如 minisign / cosign），在验签通过后再放行下载。
func (r *Release) verify() error {
	if r == nil || parseSemver(r.Version) == nil {
		return errors.New("无效的发布版本号")
	}
	if len(r.Assets) == 0 {
		return errors.New("发布清单中没有可用资产")
	}
	for name, a := range r.Assets {
		if !isSafeAssetName(name) {
			return fmt.Errorf("资产名 %q 非法", name)
		}
		if a.Name == "" {
			a.Name = name
		} else if !isSafeAssetName(a.Name) {
			return fmt.Errorf("资产 %s 的名称 %q 非法", name, a.Name)
		}
		a.SHA256 = strings.ToLower(strings.TrimSpace(a.SHA256))
		if !validSHA256(a.SHA256) {
			return fmt.Errorf("资产 %s 缺少合法 SHA-256 校验值", name)
		}
		a.URL = strings.TrimSpace(a.URL)
		u, err := url.Parse(a.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			return fmt.Errorf("资产 %s 的下载地址 %q 非法", name, a.URL)
		}
		r.Assets[name] = a
	}
	return nil
}

func latestFromFeed(ctx context.Context, feedURL string) (*Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "lumen-updater")
	res, err := metaClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("拉取更新清单失败：%w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("更新清单返回 %s", res.Status)
	}
	var rel Release
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&rel); err != nil {
		return nil, fmt.Errorf("解析更新清单失败：%w", err)
	}
	rel.Version = NormalizeVersion(rel.Version)
	if rel.Tag == "" && rel.Version != "" {
		rel.Tag = "v" + rel.Version
	}
	if err := rel.verify(); err != nil {
		return nil, err
	}
	return &rel, nil
}

type ghAssetMeta struct {
	url  string
	api  string
	size int64
}

func latestFromGitHub(ctx context.Context, repo string) (*Release, error) {
	tag, notes, page, files, err := fetchGitHubTag(ctx, repo)
	if err != nil {
		return nil, err
	}
	ver := NormalizeVersion(tag)
	if parseSemver(ver) == nil {
		return nil, fmt.Errorf("GitHub Release 标签 %q 不是合法语义化版本", tag)
	}
	base := fmt.Sprintf("%s/%s/releases/download/%s/", strings.TrimRight(githubWebBase, "/"), repo, url.PathEscape(tag))

	sumsText, err := fetchChecksums(ctx, base, tag, files)
	if err != nil {
		return nil, err
	}
	sums := parseChecksums(sumsText)
	if len(sums) == 0 {
		return nil, fmt.Errorf("版本 %s 的校验文件为空或格式无法识别", tag)
	}

	rel := &Release{
		Version: ver,
		Tag:     tag,
		Notes:   notes,
		URL:     page,
		Assets:  make(map[string]Asset, len(sums)),
	}
	for name, hash := range sums {
		meta := files[name]
		dlURL := meta.url
		if dlURL == "" {
			dlURL = base + url.PathEscape(name)
		}
		rel.Assets[name] = Asset{
			Name:   name,
			URL:    dlURL,
			API:    meta.api,
			Size:   meta.size,
			SHA256: hash,
		}
	}
	if err := rel.verify(); err != nil {
		return nil, err
	}
	return rel, nil
}

func fetchGitHubTag(ctx context.Context, repo string) (tag, notes, page string, files map[string]ghAssetMeta, err error) {
	files = map[string]ghAssetMeta{}
	apiURL := fmt.Sprintf("%s/repos/%s/releases/latest", strings.TrimRight(githubAPIBase, "/"), repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "lumen-updater")
	res, aerr := metaClient.Do(req)
	if aerr == nil {
		if res.StatusCode == http.StatusOK {
			var gh struct {
				Tag        string `json:"tag_name"`
				Body       string `json:"body"`
				Page       string `json:"html_url"`
				Draft      bool   `json:"draft"`
				Prerelease bool   `json:"prerelease"`
				Assets     []struct {
					Name string `json:"name"`
					URL  string `json:"url"`
					DL   string `json:"browser_download_url"`
					Size int64  `json:"size"`
				} `json:"assets"`
			}
			derr := json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&gh)
			res.Body.Close()
			gh.Tag = strings.TrimSpace(gh.Tag)
			if derr != nil {
				aerr = fmt.Errorf("解析 GitHub API 响应失败：%w", derr)
			} else if gh.Draft || gh.Prerelease {
				err = fmt.Errorf("GitHub Release %q 为草稿或预发布版本，不采纳为正式更新", gh.Tag)
				return
			} else if gh.Tag != "" {
				for _, a := range gh.Assets {
					files[a.Name] = ghAssetMeta{url: a.DL, api: a.URL, size: a.Size}
				}
				return gh.Tag, gh.Body, gh.Page, files, nil
			} else {
				aerr = errors.New("GitHub API 响应缺少 tag_name")
			}
		} else {
			res.Body.Close()
			aerr = fmt.Errorf("GitHub API 返回 %s", res.Status)
		}
	}

	if ctx.Err() != nil {
		if errors.Is(aerr, ctx.Err()) {
			err = fmt.Errorf("检查 GitHub 更新失败：%w", aerr)
		} else {
			err = fmt.Errorf("检查 GitHub 更新失败：%w", errors.Join(aerr, ctx.Err()))
		}
		return
	}

	// 主通道非 200 或网络错误时回退到 Web 302 重定向取 tag。
	c := *metaClient
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	webURL := fmt.Sprintf("%s/%s/releases/latest", strings.TrimRight(githubWebBase, "/"), repo)
	pr, err := http.NewRequestWithContext(ctx, http.MethodGet, webURL, nil)
	if err != nil {
		return
	}
	pr.Header.Set("User-Agent", "lumen-updater")
	pres, perr := c.Do(pr)
	if perr != nil {
		err = fmt.Errorf("检查 GitHub 更新失败：%w", errors.Join(aerr, perr))
		return
	}
	defer pres.Body.Close()
	if pres.StatusCode >= 300 && pres.StatusCode < 400 {
		if loc, lerr := url.Parse(pres.Header.Get("Location")); lerr == nil && loc != nil {
			if i := strings.LastIndex(loc.Path, "/releases/tag/"); i >= 0 {
				tag = strings.Trim(loc.Path[i+len("/releases/tag/"):], "/")
			}
		}
	}
	if tag == "" || strings.Contains(tag, "/") {
		tag = ""
		err = fmt.Errorf("未能从 GitHub 发布页解析最新版本号（%s；API：%v）", pres.Status, aerr)
		return
	}
	page = fmt.Sprintf("%s/%s/releases/tag/%s", strings.TrimRight(githubWebBase, "/"), repo, url.PathEscape(tag))
	return tag, "", page, files, nil
}

func fetchChecksums(ctx context.Context, base, tag string, files map[string]ghAssetMeta) (string, error) {
	candidates := []string{"lumen-" + tag + ".sha256", "SHA256SUMS"}
	var errs []error
	for _, name := range candidates {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		meta := files[name]
		raw := meta.url
		if raw == "" {
			raw = base + url.PathEscape(name)
		}
		text, err := fetchSmallText(ctx, raw, meta.api)
		if err == nil {
			return text, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		errs = append(errs, fmt.Errorf("%s: %w", name, err))
	}
	return "", fmt.Errorf("版本 %s 缺少 SHA-256 校验清单（%w）", tag, errors.Join(errs...))
}

// fetchSmallText 直连拉取小文本（校验清单绝不走不可信镜像）。
func fetchSmallText(ctx context.Context, raw, api string) (string, error) {
	tries := []struct {
		u   string
		api bool
	}{{raw, false}, {api, true}}
	var errs []error
	for _, t := range tries {
		if t.u == "" {
			continue
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.u, nil)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		req.Header.Set("User-Agent", "lumen-updater")
		if t.api {
			req.Header.Set("Accept", "application/octet-stream")
		}
		res, err := metaClient.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			errs = append(errs, err)
			continue
		}
		if res.StatusCode != http.StatusOK {
			res.Body.Close()
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			errs = append(errs, fmt.Errorf("%s", res.Status))
			continue
		}
		b, rerr := io.ReadAll(io.LimitReader(res.Body, maxChecksumLen+1))
		res.Body.Close()
		if rerr != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			errs = append(errs, rerr)
			continue
		}
		if len(b) > maxChecksumLen {
			errs = append(errs, errors.New("校验文件过大"))
			continue
		}
		return string(b), nil
	}
	return "", errors.Join(errs...)
}

func parseChecksums(text string) map[string]string {
	text = strings.TrimPrefix(text, "\uFEFF")
	out := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		hash := strings.ToLower(fields[0])
		name := strings.TrimPrefix(fields[1], "*")
		if !validSHA256(hash) || !isSafeAssetName(name) {
			continue
		}
		out[name] = hash
	}
	return out
}

func isSafeAssetName(name string) bool {
	return name != "" && name != "." && !strings.ContainsAny(name, `/\`) && !strings.Contains(name, "..")
}

func validSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
