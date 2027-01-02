package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/locales/zh-Hans"
	"github.com/egoist/mygo/ui"
)

const (
	appName           = "FineSub Knowledge Hub"
	legacyProfileName = "FineSub Review"
	// version is what the window shows and what an update compares against. It
	// must match mygo.json's "version": `mygo build` stamps its own copy into
	// the binary for the updater, and this one is what the UI reads. Keep the
	// CHANGELOG section in step with it too — `mygo build` takes the release
	// notes from there, and package_desktop.mjs fails when it is missing.
	version = "0.5.0"
)

func main() {
	if err := prepareDesktopProfile(); err != nil {
		log.Fatal(err)
	}
	mygo.App.SetName(profileName)
	mygo.App.SetLanguages("zh-Hans")
	client, err := newReviewClient()
	if err != nil {
		log.Fatal(err)
	}
	mygo.App.WhenReady(func() {
		app := newNativeApp(&shellService{client: client})
		app.win = mygo.NewWindow(windowOptions(app))
		app.start()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

func windowOptions(a *nativeApp) mygo.WindowOptions {
	return mygo.WindowOptions{
		Title: appName, Width: 1280, Height: 860, MinWidth: 900, MinHeight: 640,
		Content: ui.View(a.view), TitleBarStyle: mygo.TitleBarHidden, HideWindowButtons: true,
	}
}

// The API and the local model runner share the same origin-scoped cookie jar.
func newReviewClient() (*http.Client, error) {
	return &http.Client{
		Jar:     newReviewJar(),
		Timeout: 120 * time.Second,
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: 110 * time.Second,
		},
		// A redirected request could lose the session boundary. This
		// refuses them even if a call forgets to.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

// shellService owns the local previews and the shared review client.
type shellService struct {
	client    *http.Client
	localPlan *localKnowledgePlan // protected by nonokaMu
	pushPlan  *structuredPlan     // protected by nonokaMu
}

// Only HTTP links from documents may reach the system browser.
func (shellService) OpenExternal(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return fmt.Errorf("不支持的链接协议：%s", u.Scheme)
	}
	return mygo.Shell.OpenExternal(raw)
}

// Version returns the desktop version shown in the window.
func (shellService) Version() string { return version }

// SaveDownload writes the verified bytes only after a destination is chosen.
func (shellService) SaveDownload(name string, bytes []byte) (string, error) {
	if name == "" {
		name = "download.zip"
	}
	path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{DefaultPath: name, Title: "保存文件"})
	if err != nil || path == "" {
		return "", err
	}
	if err := os.WriteFile(path, bytes, 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// errUpdatesDisabled explains why no update is offered in this build.
//
// mygo.Updater reads the update feed and the public key that `mygo build`
// stamps into the executable from mygo.json's "updates"; a plain `go build`
// carries neither, so Updater.Check reports ErrUpdatesDisabled. That is not a
// failure to hide: the UI says which build it is instead of claiming an update
// was checked.
var errUpdatesDisabled = errors.New("当前为开发构建，应用内更新只在发布版可用；请到发布页下载新版")

// pendingUpdate is the update CheckUpdate found, kept for DownloadUpdate.
//
// It wraps mygo.Update rather than holding it directly: mygo's Update has no
// way to be built in a test, and the signature verification lives inside
// Install. Wrapping keeps the version (a plain string) and the install call
// (a func) separable, so a test can drive the failure path where a forged or
// tampered download is refused, which is the one that must never be reported
// as success.
type pendingUpdate struct {
	version string
	notes   string
	install func(ctx context.Context, progress func(int64, int64)) error
}

// updateMu serializes the update calls: a check and an install share the state
// below, and two downloads at once would fight over the same file.
var updateMu sync.Mutex

// pending is the update found by CheckUpdate, kept for DownloadUpdate. It is
// nil when the app is up to date, and replaced on every check.
var pending *pendingUpdate

// installed records that DownloadUpdate finished: the files on disk are the new
// version, so ApplyUpdate only has to restart into them.
var installed bool

// UpdateInfo describes an available update.
type UpdateInfo struct {
	Version  string `json:"version"`
	Notes    string `json:"notes"`
	Prepared bool   `json:"prepared"`
}

type UpdateProgressInfo struct {
	Downloaded int64 `json:"downloaded"`
	Total      int64 `json:"total"`
}

var reportUpdateProgress = func(UpdateProgressInfo) {}

// Call only while holding updateMu. A re-check cannot undo an installed update.
func preparedUpdate() *UpdateInfo {
	return &UpdateInfo{Version: pending.version, Notes: pending.notes, Prepared: true}
}

// startupCheckInterval is how long a successful check is reused at launch.
//
// GitHub's API allows 60 unauthenticated requests an hour per address, and one
// check costs two (the release list, then the manifest). The app checks once at
// every launch, so a user who restarts often — or several users behind one
// address — would spend the quota on launches. Reusing the last answer for a day
// keeps that to one check a day per machine; the user's own "重新检查" always
// asks the server, and so does installing from a cached answer.
var startupCheckInterval = 24 * time.Hour

// Backoffs for a failed check. They matter more than the success interval: once
// GitHub has answered 403, the quota is spent for the rest of the hour, so a
// launch that checks again only burns what is already gone. A plain network
// failure gets a shorter pause — the cause may be gone in a minute, and the
// user can always retry by hand.
var (
	rateLimitBackoff        = time.Hour
	transientFailureBackoff = 15 * time.Minute
)

// updateCheckCache is the last check, kept in the user data directory.
//
// A failure is cached as well as a success. Caching only successes would leave
// exactly the case that motivated the cache — a rate-limited launch — asking
// again at every start.
type updateCheckCache struct {
	AppVersion string `json:"appVersion"`
	CheckedAt  string `json:"checkedAt"`
	ExpiresAt  string `json:"expiresAt"`
	Version    string `json:"version"`
	Notes      string `json:"notes"`
	// Error holds the already-localized message of a failed check.
	Error string `json:"error,omitempty"`
}

// updateChecker is mygo.Updater.Check. It is a variable so a test can drive the
// paths around it: mygo.Update has unexported fields and cannot be built here.
var updateChecker = func(ctx context.Context) (*mygo.Update, error) {
	return mygo.Updater.Check(ctx)
}

// updateCacheDir overrides where the last check is remembered. Empty means the
// app's user data directory; tests point it at a temporary one.
var updateCacheDir string

// updateCachePath is where the last check is remembered.
func updateCachePath() (string, error) {
	if updateCacheDir != "" {
		return filepath.Join(updateCacheDir, "update-check.json"), nil
	}
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "update-check.json"), nil
}

// readUpdateCache returns the last check when it is still valid. A missing,
// unreadable or expired cache means "check now": the file only saves quota, it
// must never be a reason to hide an update for longer than it says.
func readUpdateCache(now time.Time) (updateCheckCache, bool) {
	path, err := updateCachePath()
	if err != nil {
		return updateCheckCache{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return updateCheckCache{}, false
	}
	var cache updateCheckCache
	if err := json.Unmarshal(data, &cache); err != nil {
		return updateCheckCache{}, false
	}
	// Never reuse a pre-upgrade answer in the new executable.
	if cache.AppVersion != version {
		return updateCheckCache{}, false
	}
	checked, err := time.Parse(time.RFC3339, cache.CheckedAt)
	if err != nil {
		return updateCheckCache{}, false
	}
	expires, err := time.Parse(time.RFC3339, cache.ExpiresAt)
	if err != nil {
		return updateCheckCache{}, false
	}
	// A clock that moved backwards must not pin an old answer: treat a check
	// dated in the future as expired.
	if now.Before(checked) || !now.Before(expires) {
		return updateCheckCache{}, false
	}
	return cache, true
}

// writeUpdateCache records a check, successful or not.
func writeUpdateCache(info UpdateInfo, checkErr error, now time.Time) {
	path, err := updateCachePath()
	if err != nil {
		return
	}
	lifetime := startupCheckInterval
	entry := updateCheckCache{
		AppVersion: version,
		CheckedAt:  now.UTC().Format(time.RFC3339),
		Version:    info.Version,
		Notes:      info.Notes,
	}
	if checkErr != nil {
		entry.Error = checkErr.Error()
		lifetime = transientFailureBackoff
		if matchesAny(strings.ToLower(checkErr.Error()), rateLimitMarkers) {
			lifetime = rateLimitBackoff
		}
	}
	entry.ExpiresAt = now.Add(lifetime).UTC().Format(time.RFC3339)
	data, err := json.Marshal(entry)
	if err != nil {
		return
	}
	// Best effort: failing to remember a check costs quota, not correctness.
	if os.MkdirAll(filepath.Dir(path), 0o755) == nil {
		_ = os.WriteFile(path, data, 0o644)
	}
}

// describeUpdateError turns mygo's error into something a user can act on.
//
// The three failures need different actions: a network problem is theirs to fix,
// a 403 means waiting out GitHub's hourly limit, and "no release published" means
// there is nothing to install yet. mygo wraps these without exported sentinels
// (only ErrUpdatesDisabled and ErrNotPublished exist, and ErrNotPublished lives in
// an internal package), so the classification reads the error text. That is
// fragile against a mygo upgrade — the wording is matched here, and
// TestDescribeUpdateError pins the samples taken from updater.go — so anything
// unrecognized keeps the original message instead of being mislabelled.
func describeUpdateError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, mygo.ErrUpdatesDisabled) {
		return errUpdatesDisabled
	}
	message := err.Error()
	lower := strings.ToLower(message)
	switch {
	case matchesAny(lower, rateLimitMarkers):
		return fmt.Errorf("更新源暂时拒绝访问：GitHub 接口对同一地址每小时限 60 次，本次请求已用尽。请约一小时后重试；当前版本可正常使用: %w", err)
	case matchesAny(lower, notPublishedMarkers):
		return fmt.Errorf("更新源还没有发布新版本，暂无可安装的更新；当前版本可正常使用: %w", err)
	case matchesAny(lower, networkFailureMarkers):
		return fmt.Errorf("无法连接更新源，请检查网络后重试；如使用代理或企业网络，可能无法访问 api.github.com: %w", err)
	}
	return fmt.Errorf("检查更新失败：%s: %w", message, err)
}

// describeInstallError is describeUpdateError for the download-and-install step,
// where the consequence is different: the app is unchanged, and the user needs
// to know that rather than being told the check failed.
func describeInstallError(err error) error {
	if err == nil {
		return nil
	}
	message := err.Error()
	lower := strings.ToLower(message)
	switch {
	case strings.Contains(lower, "not signed with the app's key"),
		strings.Contains(lower, "signature"):
		return fmt.Errorf("更新包签名校验未通过，未安装任何内容，当前版本未改变。请重试；若反复失败请到发布页手动下载: %w", err)
	case strings.Contains(lower, "downloaded ") && strings.Contains(lower, "want "),
		strings.Contains(lower, "invalid size"):
		return fmt.Errorf("更新包大小与清单不符，未安装任何内容，当前版本未改变。请重试: %w", err)
	case matchesAny(lower, networkFailureMarkers):
		return fmt.Errorf("下载更新时连接中断，未安装任何内容，当前版本未改变。请检查网络后重试: %w", err)
	case strings.Contains(lower, "cannot write next to the app"):
		return fmt.Errorf("无法写入程序所在目录（可能没有权限，或程序位于受保护位置）。请把程序移到用户可写目录后重试: %w", err)
	}
	return fmt.Errorf("安装更新失败，当前版本未改变：%s: %w", message, err)
}

// matchesAny reports whether s contains one of the markers.
func matchesAny(s string, markers []string) bool {
	for _, marker := range markers {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}

// rateLimitMarkers identify GitHub's hourly limit rather than a bad request.
var rateLimitMarkers = []string{"403", "429", "rate limit", "api rate"}

// notPublishedMarkers identify "there is nothing to install yet".
var notPublishedMarkers = []string{"no release is published", "404"}

// networkFailureMarkers are the fragments Go's HTTP stack puts in transport
// errors, as opposed to an answer from the server.
var networkFailureMarkers = []string{
	"dial tcp", "no such host", "connection refused", "connection reset",
	"network is unreachable", "i/o timeout", "deadline exceeded",
	"tls handshake", "proxyconnect", "unexpected eof", "server misbehaving",
}

// CheckUpdate asks the update feed for a newer version, ignoring any cache.
//
// A nil result without an error means the installed version is up to date.
func (shellService) CheckUpdate() (*UpdateInfo, error) {
	updateMu.Lock()
	defer updateMu.Unlock()
	return checkLocked(time.Now())
}

// CheckUpdateStartup is CheckUpdate for the check the app runs at launch: it
// reuses the last answer while that answer is still valid.
//
// A cached answer for a newer version cannot install on its own, because the
// update object mygo returns is not serializable; DownloadUpdate therefore checks
// again before installing when nothing is pending. A cached failure is returned
// as the same message, so a rate-limited launch does not ask the server again
// until the hour is up — and the user still has "重新检查" to ask now.
func (shellService) CheckUpdateStartup() (*UpdateInfo, error) {
	updateMu.Lock()
	defer updateMu.Unlock()
	now := time.Now()
	if installed && pending != nil {
		return preparedUpdate(), nil
	}
	if cache, ok := readUpdateCache(now); ok {
		if cache.Error != "" {
			return nil, errors.New(cache.Error)
		}
		if cache.Version != "" {
			// Show the cached result. Installation rechecks the server.
			return &UpdateInfo{Version: cache.Version, Notes: cache.Notes, Prepared: false}, nil
		}
		return nil, nil
	}
	return checkLocked(now)
}

// checkLocked performs a check and records it. Callers hold updateMu.
func checkLocked(now time.Time) (*UpdateInfo, error) {
	if installed && pending != nil {
		return preparedUpdate(), nil
	}
	// A failed fresh check must invalidate any older install handle.
	pending = nil
	installed = false
	// Ten seconds: a check that hangs must not hold the UI.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	found, err := updateChecker(ctx)
	if err != nil {
		described := describeUpdateError(err)
		// A development build has no feed at all; remembering that would only
		// hide the message behind a stale file, so it is not cached.
		if !errors.Is(described, errUpdatesDisabled) {
			writeUpdateCache(UpdateInfo{}, described, now)
		}
		return nil, described
	}
	installed = false
	if found == nil {
		pending = nil
		writeUpdateCache(UpdateInfo{}, nil, now)
		return nil, nil
	}
	// Install is called later by DownloadUpdate; the closure keeps the update
	// mygo returned without this package depending on its unexported state.
	up := found
	pending = &pendingUpdate{
		version: up.Version,
		notes:   up.Notes,
		install: up.Install,
	}
	info := UpdateInfo{Version: up.Version, Notes: up.Notes, Prepared: false}
	writeUpdateCache(info, nil, now)
	return &info, nil
}

// DownloadUpdate downloads the update CheckUpdate found, verifies its
// signature, and replaces the files on disk.
//
// The replacement happens here, not in ApplyUpdate: on Windows mygo's Install
// unpacks the archive and renames it over the installed executable right away
// (only macOS defers the swap to a helper at exit). So closing the dialog after
// this point does not cancel anything — the new version runs at the next
// launch. That is why the UI says "下载并安装" rather than "下载": offering a
// cancel that cancels nothing is worse than saying what happens. A genuinely
// cancellable two-step would mean not using mygo's Install and staging the swap
// ourselves; that is a separate change, together with the leftover .old-<pid>
// files mygo can leave on Windows.
func (shellService) DownloadUpdate(version string) error {
	updateMu.Lock()
	defer updateMu.Unlock()
	if installed {
		if pending != nil && pending.version == version {
			return nil
		}
		return errors.New("更新已安装，请先重启")
	}
	if pending == nil || pending.version != version {
		// The version can come from a cached startup check, whose update object
		// mygo does not let us keep across launches. Ask again before installing:
		// never install on the strength of a remembered answer, and give a clear
		// message if the newer version has gone away since.
		info, err := checkLocked(time.Now())
		if err != nil {
			return err
		}
		if pending == nil || pending.version != version {
			if info == nil || info.Version == "" {
				return fmt.Errorf("%s 已不可用：更新源当前没有更新的版本，可能已撤回，请重新检查", version)
			}
			return fmt.Errorf("更新源提供的是 %s，不是 %s，请重新检查", info.Version, version)
		}
	}
	// Downloads of a desktop build are tens of megabytes; twenty minutes is
	// generous for a slow link while still bounded.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	// Install verifies the signature before touching the installed files: a
	// forged, tampered or wrong-sized download returns here with the files
	// untouched. The error must reach the page — a silent failure would tell the
	// user the update is ready when nothing was installed.
	if err := pending.install(ctx, func(downloaded, total int64) {
		reportUpdateProgress(UpdateProgressInfo{Downloaded: downloaded, Total: total})
	}); err != nil {
		pending = nil
		installed = false
		return describeInstallError(err)
	}
	installed = true
	if path, err := updateCachePath(); err == nil {
		_ = os.Remove(path)
	}
	return nil
}

// ApplyUpdate restarts the app into the version DownloadUpdate installed.
//
// mygo.App.Relaunch starts the executable now on disk and does not return.
func (shellService) ApplyUpdate() error {
	updateMu.Lock()
	ready := installed
	updateMu.Unlock()
	if !ready {
		return errors.New("没有已下载的更新，请先下载")
	}
	mygo.App.Relaunch()
	return nil
}

// SaveUpdateCopy keeps the downloaded version where the user chooses.
//
// mygo downloads the update into its own staging directory and swaps it in
// place, so there is no separate archive to hand over. The user wants "save a
// copy and keep using this version", which the release page provides; saying so
// beats returning a path that does not exist.
func (shellService) SaveUpdateCopy() (string, error) {
	return "", errors.New("请到发布页下载新版保存，应用内更新会直接替换当前版本")
}
