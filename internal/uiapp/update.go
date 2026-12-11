package uiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	DefaultAppVersion  = "v1.0.0"
	DefaultGitHubOwner = "BitterG"
	DefaultGitHubRepo  = "GBFR-LobbyBrowser"
	DefaultReleasesURL = "https://github.com/BitterG/GBFR-LobbyBrowser/releases"
)

// ReleaseInfo holds normalized metadata for the latest published GitHub Release.
type ReleaseInfo struct {
	TagName     string
	Name        string
	HTMLURL     string
	PublishedAt string
	NoReleases  bool
}

// UpdateChecker queries a release source and returns the latest published release info.
type UpdateChecker func(ctx context.Context) (*ReleaseInfo, error)

// NormalizeVersionDisplay normalizes an app or release version for UI display (e.g. "1.0.0" -> "v1.0.0").
func NormalizeVersionDisplay(v string) string {
	s := strings.TrimSpace(v)
	if s == "" {
		return DefaultAppVersion
	}
	if s[0] >= '0' && s[0] <= '9' {
		return "v" + s
	}
	if s[0] == 'V' {
		return "v" + s[1:]
	}
	return s
}

type parsedSemver struct {
	core []int
	pre  []string
}

func parseSemver(raw string) parsedSemver {
	s := strings.TrimSpace(raw)
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "release-") {
		s = s[len("release-"):]
	}
	if len(s) > 0 && (s[0] == 'v' || s[0] == 'V') {
		s = s[1:]
	}
	var prePart string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		prePart = s[idx+1:]
		s = s[:idx]
	}
	coreStrs := strings.Split(s, ".")
	core := make([]int, 0, len(coreStrs))
	for _, seg := range coreStrs {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			core = append(core, 0)
			continue
		}
		n, err := strconv.Atoi(seg)
		if err != nil {
			// Extract leading digits if a segment has a trailing non-digit suffix.
			i := 0
			for i < len(seg) && seg[i] >= '0' && seg[i] <= '9' {
				i++
			}
			if i > 0 {
				n, _ = strconv.Atoi(seg[:i])
			} else {
				n = 0
			}
		}
		core = append(core, n)
	}
	var pre []string
	if prePart != "" {
		pre = strings.Split(prePart, ".")
	}
	return parsedSemver{core: core, pre: pre}
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// CompareVersions compares two semantic version strings.
// Returns >0 if a > b, <0 if a < b, and 0 if equal.
func CompareVersions(a, b string) int {
	pa := parseSemver(a)
	pb := parseSemver(b)

	n := len(pa.core)
	if len(pb.core) > n {
		n = len(pb.core)
	}
	for i := 0; i < n; i++ {
		va, vb := 0, 0
		if i < len(pa.core) {
			va = pa.core[i]
		}
		if i < len(pb.core) {
			vb = pb.core[i]
		}
		if va != vb {
			if va > vb {
				return 1
			}
			return -1
		}
	}

	// SemVer 2.0.0: a normal version has higher precedence than a pre-release version.
	if len(pa.pre) == 0 && len(pb.pre) == 0 {
		return 0
	}
	if len(pa.pre) == 0 {
		return 1
	}
	if len(pb.pre) == 0 {
		return -1
	}

	pn := len(pa.pre)
	if len(pb.pre) < pn {
		pn = len(pb.pre)
	}
	for i := 0; i < pn; i++ {
		sa, sb := pa.pre[i], pb.pre[i]
		if sa == sb {
			continue
		}
		da, db := isAllDigits(sa), isAllDigits(sb)
		switch {
		case da && db:
			na, _ := strconv.Atoi(sa)
			nb, _ := strconv.Atoi(sb)
			if na > nb {
				return 1
			}
			if na < nb {
				return -1
			}
		case da:
			return -1
		case db:
			return 1
		default:
			if sa > sb {
				return 1
			}
			return -1
		}
	}
	if len(pa.pre) > len(pb.pre) {
		return 1
	}
	if len(pa.pre) < len(pb.pre) {
		return -1
	}
	return 0
}

// NewGitHubUpdateChecker returns an UpdateChecker querying GitHub Releases for owner/repo.
func NewGitHubUpdateChecker(owner, repo, appVersion string) UpdateChecker {
	apiLatest := fmt.Sprintf("https://api.github.com/repos/%s/%s/releases/latest", owner, repo)
	webLatest := fmt.Sprintf("https://github.com/%s/%s/releases/latest", owner, repo)
	releasesURL := fmt.Sprintf("https://github.com/%s/%s/releases", owner, repo)
	ua := fmt.Sprintf("GBFR-LobbyBrowser/%s", NormalizeVersionDisplay(appVersion))
	return newGitHubUpdateCheckerWithURLs(apiLatest, webLatest, releasesURL, ua, nil)
}

func newGitHubUpdateCheckerWithURLs(apiLatestURL, webLatestURL, releasesURL, userAgent string, httpClient *http.Client) UpdateChecker {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 8 * time.Second}
	}
	return func(ctx context.Context) (*ReleaseInfo, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiLatestURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("User-Agent", userAgent)

		resp, err := httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()

		switch resp.StatusCode {
		case http.StatusOK:
			var payload struct {
				TagName     string `json:"tag_name"`
				Name        string `json:"name"`
				HTMLURL     string `json:"html_url"`
				PublishedAt string `json:"published_at"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
				return nil, fmt.Errorf("解析 GitHub Release 响应失败: %w", err)
			}
			tag := strings.TrimSpace(payload.TagName)
			if tag == "" {
				return &ReleaseInfo{NoReleases: true, HTMLURL: releasesURL}, nil
			}
			htmlURL := strings.TrimSpace(payload.HTMLURL)
			if htmlURL == "" {
				htmlURL = releasesURL
			}
			return &ReleaseInfo{
				TagName:     tag,
				Name:        strings.TrimSpace(payload.Name),
				HTMLURL:     htmlURL,
				PublishedAt: strings.TrimSpace(payload.PublishedAt),
			}, nil

		case http.StatusNotFound:
			return &ReleaseInfo{NoReleases: true, HTMLURL: releasesURL}, nil

		case http.StatusForbidden, http.StatusTooManyRequests:
			// Unauthenticated GitHub API rate limit hit; fall back to web /releases/latest redirect.
			return checkGitHubWebLatestRedirect(ctx, webLatestURL, releasesURL, userAgent, httpClient)

		default:
			return nil, fmt.Errorf("GitHub 返回状态码 %d", resp.StatusCode)
		}
	}
}

func checkGitHubWebLatestRedirect(ctx context.Context, webLatestURL, releasesURL, userAgent string, baseClient *http.Client) (*ReleaseInfo, error) {
	noRedirectClient := *baseClient
	noRedirectClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, webLatestURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)

	resp, err := noRedirectClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return &ReleaseInfo{NoReleases: true, HTMLURL: releasesURL}, nil
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		loc := strings.TrimSpace(resp.Header.Get("Location"))
		if loc == "" {
			return &ReleaseInfo{NoReleases: true, HTMLURL: releasesURL}, nil
		}
		resolved := loc
		if baseU, err1 := url.Parse(webLatestURL); err1 == nil {
			if locU, err2 := url.Parse(loc); err2 == nil {
				resolved = baseU.ResolveReference(locU).String()
			}
		}
		const marker = "/releases/tag/"
		if idx := strings.Index(resolved, marker); idx >= 0 {
			rawTag := resolved[idx+len(marker):]
			if cut := strings.IndexAny(rawTag, "?#/"); cut >= 0 {
				rawTag = rawTag[:cut]
			}
			if decoded, err := url.PathUnescape(rawTag); err == nil {
				rawTag = decoded
			}
			rawTag = strings.TrimSpace(rawTag)
			if rawTag != "" {
				return &ReleaseInfo{
					TagName: rawTag,
					HTMLURL: resolved,
				}, nil
			}
		}
		if strings.HasSuffix(strings.TrimRight(resolved, "/"), "/releases") {
			return &ReleaseInfo{NoReleases: true, HTMLURL: releasesURL}, nil
		}
	}
	return nil, fmt.Errorf("GitHub 限流且网页检测返回状态码 %d", resp.StatusCode)
}

// CheckForUpdates asynchronously queries GitHub Releases and updates Settings UI feedback.
func (a *AppState) CheckForUpdates() {
	a.startUpdateCheck(true)
}

// CheckForUpdatesOnStartup silently checks GitHub Releases in the background on startup
// and opens a non-blocking floating reminder card only when a newer version is available.
func (a *AppState) CheckForUpdatesOnStartup() {
	a.startUpdateCheck(false)
}

func (a *AppState) startUpdateCheck(manual bool) {
	if a.checkUpdate == nil || a.closed.Load() {
		return
	}
	if manual {
		a.updateManualPending.Store(true)
	}
	if !a.bgUpdateChecking.CompareAndSwap(false, true) {
		if manual {
			a.updateChecking = true
			a.updateErr = ""
			a.invalidate()
		}
		return
	}
	a.updateChecking = true
	if manual {
		a.updateErr = ""
	}
	a.invalidate()

	checker := a.checkUpdate
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		info, err := checker(ctx)
		cancel()

		a.runOnMain(func() {
			isManual := a.updateManualPending.Swap(false)
			a.bgUpdateChecking.Store(false)
			a.updateChecking = false
			if a.closed.Load() {
				return
			}
			if err != nil {
				if isManual {
					a.updateHasNew = false
					a.updateLatestTag = ""
					a.updateReleaseName = ""
					a.updateStatus = ""
					a.updateErr = fmt.Sprintf("检测失败：%v", err)
					a.updateURL = DefaultReleasesURL
				}
				a.invalidate()
				return
			}
			if info == nil || info.NoReleases || strings.TrimSpace(info.TagName) == "" {
				a.updateHasNew = false
				a.updateLatestTag = ""
				a.updateReleaseName = ""
				a.updatePromptOpen = false
				a.updateErr = ""
				a.updateURL = DefaultReleasesURL
				if info != nil && strings.TrimSpace(info.HTMLURL) != "" {
					a.updateURL = strings.TrimSpace(info.HTMLURL)
				}
				a.updateStatus = fmt.Sprintf("当前已是最新版本（%s，暂无已发布的 Release）", a.appVersion)
				a.invalidate()
				return
			}

			latestDisp := NormalizeVersionDisplay(info.TagName)
			targetURL := strings.TrimSpace(info.HTMLURL)
			if targetURL == "" {
				targetURL = DefaultReleasesURL
			}
			relName := strings.TrimSpace(info.Name)
			if relName == info.TagName || NormalizeVersionDisplay(relName) == latestDisp {
				relName = ""
			}
			a.updateLatestTag = latestDisp
			a.updateReleaseName = relName
			a.updateURL = targetURL
			a.updateErr = ""

			if CompareVersions(info.TagName, a.appVersion) > 0 {
				a.updateHasNew = true
				msg := fmt.Sprintf("发现新版本 %s（当前 %s）", latestDisp, a.appVersion)
				if relName != "" {
					msg += " · " + relName
				}
				a.updateStatus = msg
				if !isManual {
					a.updatePromptOpen = true
				}
			} else {
				a.updateHasNew = false
				a.updatePromptOpen = false
				a.updateStatus = fmt.Sprintf("当前已是最新版本（%s）", a.appVersion)
			}
			a.invalidate()
		})
	}()
}

// renderUpdatePrompt shows a compact non-modal corner popup when a newer version is found on startup.
// It uses ui.Overlay without ui.Modal so normal clicks, scrolling, and shortcuts remain unblocked.
func (a *AppState) renderUpdatePrompt(c *ui.Context) {
	if !a.updatePromptOpen || !a.updateHasNew || a.settingsOpen || a.pwModalOpen {
		return
	}
	winW, winH := c.Size()
	compact := isCompactChrome(winW, winH)
	scale := a.fontScale()

	cardW := float32(304) * scale
	if compact {
		cardW = 268 * scale
	}
	if winW > 48 && cardW > winW-24 {
		cardW = winW - 24
	}
	rightOff := float32(18)
	bottomOff := float32(56) * scale
	if compact {
		rightOff = 12
		bottomOff = 44 * scale
	}
	if winH > 0 && bottomOff > winH*0.35 {
		bottomOff = 12
	}

	ui.Overlay(c, func() {
		ui.Column(c.Key("startup-update-popup")).
			Absolute().
			Right(rightOff).
			Bottom(bottomOff).
			Width(cardW).
			Background(ColCardBg).
			Border(1, ColGold).
			Radius(8).
			Padding(10, 12).
			Gap(8).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.48)).
			Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).MinWidth(0).Children(func() {
					ui.Text(c, "发现新版本").FontSize(a.fontSize(0)).Bold().TextColor(ColGoldSoft).SingleLine()
					pillScaled(c, a.updateLatestTag, ColOpenBg, ColOpenText, a.fontSize(-2))
					ui.Spacer(c)
					ui.Textf(c, "当前 %s", a.appVersion).FontSize(a.fontSize(-2)).TextColor(ColSilver).SingleLine()
				})
				desc := "GitHub Releases 已发布新版本，可随时前往下载更新。"
				if a.updateReleaseName != "" {
					desc = a.updateReleaseName
				}
				ui.Text(c, desc).FontSize(a.fontSize(-1)).TextColor(ColIvory).SingleLine().Ellipsis("…").MinWidth(0)
				ui.Row(c).Justify(ui.End).AlignItems(ui.Center).Gap(8).Children(func() {
					if ui.Button(c.Key("upd-later"), "稍后").Padding(4, 10).Clicked() {
						a.updatePromptOpen = false
					}
					if ui.PrimaryButton(c.Key("upd-now"), "立即更新").Padding(4, 10).Clicked() {
						a.updatePromptOpen = false
						if a.openURL != nil {
							_ = a.openURL(a.updateURL)
						}
					}
				})
			})
	})
}
