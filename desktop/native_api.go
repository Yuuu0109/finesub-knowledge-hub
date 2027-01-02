package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"unicode"
)

const defaultServer = "https://49.234.185.63"

// Copy this value before starting work. Session changes cancel its context
// and replace the CSRF token together, without mutating in-flight requests.
type teamAPI struct {
	client *http.Client
	server string
	ctx    context.Context
	csrf   string
}

type object = map[string]any

func str(o object, key string) string {
	switch x := o[key].(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int, int64, json.Number:
		return fmt.Sprint(x)
	}
	return ""
}
func num(o object, key string) int       { n, _ := strconv.Atoi(str(o, key)); return n }
func yes(o object, key string) bool      { v, _ := o[key].(bool); return v }
func obj(o object, key string) object    { v, _ := o[key].(object); return v }
func rows(o object, key string) []object { return objects(o[key]) }
func objects(v any) []object {
	if x, ok := v.([]object); ok {
		return x
	}
	list, _ := v.([]any)
	out := make([]object, 0, len(list))
	for _, item := range list {
		if x, ok := item.(object); ok {
			out = append(out, x)
		}
	}
	return out
}

var teamLabels = map[string]string{
	"pending":             "待确认",
	"approved":            "已通过",
	"rejected":            "已驳回",
	"needs_changes":       "待补充",
	"queued":              "排队中",
	"processing":          "处理中",
	"preview":             "待确认",
	"confirmed":           "已导入",
	"failed":              "失败",
	"ready":               "已发布",
	"approve":             "建议通过",
	"changes":             "建议修改",
	"reject":              "建议驳回",
	"evidence":            "证据不足",
	"reply":               "回复",
	"note":                "备注",
	"open":                "未处理",
	"accepted":            "已采纳",
	"partial":             "部分采纳",
	"declined":            "未采纳",
	"more_evidence":       "待补证",
	"new":                 "新增",
	"changed":             "修改",
	"duplicate":           "重复",
	"invalid":             "无法导入",
	"renamed":             "重命名",
	"deleted":             "删除",
	"common":              "通用知识",
	"streamer":            "主播档案",
	"style":               "翻译风格",
	"translation":         "翻译纠错",
	"pure_new":            "新增",
	"additive_clean":      "补充",
	"field_conflict":      "内容冲突",
	"entity_ambiguity":    "疑似重名",
	"unstructured_note":   "待整理笔记",
	"not_needed":          "无需模型",
	"leased":              "本机处理中",
	"completed":           "模型已完成",
	"committed":           "已入审",
	"skipped":             "已跳过",
	"collecting":          "收集中",
	"analyzing":           "待模型汇总",
	"partially_committed": "部分已入审",
}

func label(s string) string {
	if t := teamLabels[s]; t != "" {
		return t
	}
	return s
}

type uploadFile struct {
	Field, Name string
	Data        []byte
}
type uploadForm struct {
	Fields map[string]string
	Values url.Values
	Files  []uploadFile
}

func requestBody(in any) (io.Reader, string, error) {
	if in == nil {
		return nil, "", nil
	}
	form, ok := in.(uploadForm)
	if !ok {
		data, err := json.Marshal(in)
		return bytes.NewReader(data), "application/json", err
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range form.Fields {
		if err := w.WriteField(k, v); err != nil {
			return nil, "", err
		}
	}
	for k, values := range form.Values {
		for _, v := range values {
			if err := w.WriteField(k, v); err != nil {
				return nil, "", err
			}
		}
	}
	for _, f := range form.Files {
		if strings.ContainsAny(f.Name+f.Field, "\r\n\x00") {
			return nil, "", errors.New("文件名无效")
		}
		part, err := w.CreateFormFile(f.Field, f.Name)
		if err != nil {
			return nil, "", err
		}
		if _, err = part.Write(f.Data); err != nil {
			return nil, "", err
		}
	}
	return &buf, w.FormDataContentType(), w.Close()
}

type teamError struct {
	code    int
	detail  string
	expired bool
}

func (e *teamError) Error() string { return e.detail }
func statusOf(err error) int {
	var e *teamError
	if errors.As(err, &e) {
		return e.code
	}
	return 0
}
func expiredSession(err error) bool { var e *teamError; return errors.As(err, &e) && e.expired }
func redactTeam(s string) string {
	u, _ := url.Parse(defaultServer)
	return strings.NewReplacer(defaultServer, "团队服务器", u.Hostname(), "团队服务器").Replace(s)
}

func responseError(p string, res *http.Response) error {
	var body object
	_ = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&body)
	detail := str(body, "detail")
	if detail == "" {
		var fields []string
		for _, entry := range rows(body, "detail") {
			loc, _ := entry["loc"].([]any)
			var names []string
			for i, part := range loc {
				if i > 0 {
					names = append(names, fmt.Sprint(part))
				}
			}
			fields = append(fields, strings.TrimSpace(strings.Join(names, ".")+" "+str(entry, "msg")))
		}
		detail = strings.Join(fields, "；")
	}
	if detail == "" {
		detail = fmt.Sprintf("请求失败（HTTP %d）", res.StatusCode)
	}
	p, _, _ = strings.Cut(p, "?")
	auth := p == "/auth/login" || p == "/auth/register" || p == "/auth/sign-in"
	if p == "/auth/register" || p == "/auth/join" {
		detail = strings.Replace(detail, "邀请码", "团队口令", 1)
	}
	expired := !auth && (res.StatusCode == 401 || res.StatusCode == 403 && strings.HasPrefix(detail, "会话校验失败"))
	return &teamError{res.StatusCode, redactTeam(detail), expired}
}

func teamURL(server, p string) (string, error) {
	origin, err := validateReviewServerOrigin(server)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(p)
	if err != nil || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\\#") || strings.IndexFunc(p, unicode.IsSpace) >= 0 || strings.ContainsAny(u.Path, "\\\x00") || strings.HasPrefix(u.Path, "//") || !strings.HasPrefix(path.Clean("/api"+u.Path), "/api/") {
		return "", errors.New("无效的 API 路径")
	}
	for seg := range strings.SplitSeq(u.Path, "/") {
		if seg == ".." || seg == "." {
			return "", errors.New("API 路径不能离开团队服务")
		}
	}
	return origin + "/api" + p, nil
}

func (api teamAPI) request(method, p string, in any) (*http.Response, error) {
	target, err := teamURL(api.server, p)
	if err != nil {
		return nil, err
	}
	body, content, err := requestBody(in)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(api.ctx, method, target, body)
	if err != nil {
		return nil, errors.New("请求地址无效")
	}
	if content != "" {
		req.Header.Set("Content-Type", content)
	}
	if api.csrf != "" {
		req.Header.Set("X-CSRF-Token", api.csrf)
	}
	res, err := api.client.Do(req)
	if err != nil {
		if api.ctx.Err() != nil {
			return nil, api.ctx.Err()
		}
		return nil, errors.New("无法连接团队服务器，请检查网络后重试")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		defer res.Body.Close()
		return nil, responseError(p, res)
	}
	return res, nil
}

func (api teamAPI) call(method, p string, in, out any) error {
	res, err := api.request(method, p, in)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if out != nil && res.StatusCode != http.StatusNoContent {
		if err = json.NewDecoder(res.Body).Decode(out); err != nil {
			return errors.New("无法读取团队服务器响应")
		}
	} else {
		_, err = io.Copy(io.Discard, res.Body)
		if err != nil {
			return err
		}
	}
	return api.ctx.Err()
}

func downloadName(header string) string {
	_, params, _ := mime.ParseMediaType(header)
	name := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune("<>:\"/\\|?*", r) {
			return '_'
		}
		return r
	}, params["filename"])
	if len([]rune(name)) > 180 {
		name = string([]rune(name)[:180])
	}
	name = strings.Trim(name, " .")
	if name == "" {
		return "download.zip"
	}
	return name
}
func (api teamAPI) download(p string) ([]byte, string, error) {
	res, err := api.request("GET", p, nil)
	if err != nil {
		return nil, "", err
	}
	defer res.Body.Close()
	const limit = 512 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > limit {
		return nil, "", errors.New("文件超过 512 MB")
	}
	return data, downloadName(res.Header.Get("Content-Disposition")), api.ctx.Err()
}
func (a *nativeApp) get(path string, out any, done func()) {
	api := a.api
	a.run("正在加载", func() error { return api.call("GET", path, nil, out) }, done)
}
func (a *nativeApp) post(path string, in, out any, done func()) {
	api := a.api
	a.run("正在提交", func() error { return api.call("POST", path, in, out) }, done)
}
