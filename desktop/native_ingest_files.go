package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo"
)

var (
	contributionExt     = []string{"md", "zip", "jsonl"}
	mergeSourceExt      = []string{"md", "zip", "txt", "csv", "tsv"}
	materialExt         = []string{"txt", "html", "htm", "wiki"}
	knowledgeCategories = []string{"common", "streamer", "style"}
)

// Read once on selection. The preview, confirmation and any explicit retry use
// these bytes even if the file is changed or removed in the meantime.
type ingestFiles struct {
	files        []uploadFile
	relativeJSON string
	size         int
}

func (f ingestFiles) description() string {
	if len(f.files) == 0 {
		return "尚未选择文件"
	}
	if len(f.files) == 1 {
		return f.files[0].Name
	}
	return fmt.Sprintf("%d 个文件 · %.2f MB", len(f.files), float64(f.size)/(1<<20))
}

func (f *ingestFiles) add(path, field, name string, limit int) error {
	if err := checkSourcePath(path); err != nil {
		return err
	}
	if strings.ContainsAny(name, "\r\n") {
		return errors.New("文件名不能包含换行符")
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		return err
	}
	if !stat.Mode().IsRegular() {
		return errors.New("请选择普通文件")
	}
	remaining := min(limit, sourceMaxBytes-f.size)
	data, err := io.ReadAll(io.LimitReader(file, int64(remaining)+1))
	if err != nil {
		return err
	}
	if len(data) > remaining {
		switch {
		case limit == 100000:
			return errors.New("请只选择 100 KB 以内的短文本或表格")
		case remaining == sourceMaxFile && limit == sourceMaxFile:
			return errors.New("目录内单个文件上限 2 MB")
		default:
			return errors.New("单批上传总量不能超过 30 MB")
		}
	}
	f.files = append(f.files, uploadFile{Field: field, Name: name, Data: data})
	f.size += len(data)
	return nil
}

func readRenderedUpload(root string) (ingestFiles, error) {
	var data ingestFiles
	if filepath.Base(root) != "rendered" {
		return data, errors.New("请直接选择 rendered 文件夹")
	}
	if err := checkSourcePath(root); err != nil {
		return data, err
	}
	var names []string
	seen := map[string]bool{}
	for _, cat := range knowledgeCategories {
		dir := filepath.Join(root, cat)
		if err := isRegularEntry(dir); err != nil {
			return ingestFiles{}, err
		}
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return ingestFiles{}, err
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".md") {
				continue
			}
			if len(names) >= 900 {
				return ingestFiles{}, errors.New("超过 900 个文件时，请改用 ZIP")
			}
			rel := "rendered/" + cat + "/" + name
			key := strings.ToLower(rel)
			if seen[key] {
				return ingestFiles{}, errors.New("目录内存在同名词条")
			}
			seen[key] = true
			if err := data.add(filepath.Join(dir, name), "folder", name, sourceMaxFile); err != nil {
				return ingestFiles{}, err
			}
			names = append(names, rel)
		}
	}
	if len(names) == 0 {
		return ingestFiles{}, errors.New("请直接选择含有 common、streamer 或 style 知识正文的 rendered 文件夹")
	}
	encoded, err := json.Marshal(names)
	if err != nil {
		return ingestFiles{}, err
	}
	data.relativeJSON = string(encoded)
	return data, nil
}

func ingestAllowed(path string, ext []string) bool {
	return slices.Contains(ext, strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), "."))
}

// Unlike rendered contributions, admin imports preserve a directory tree, so
// categories and indices stay together. Hidden paths and links never qualify.
func readImportUpload(paths []string) (ingestFiles, error) {
	var f ingestFiles
	add := func(path, name string) error {
		if len(f.files) >= 200 {
			return errors.New("导入批次最多上传 200 个文件")
		}
		if !ingestAllowed(name, contributionExt) {
			return errors.New("仅可导入 ZIP、Markdown 和 JSONL 文件")
		}
		return f.add(path, "files", name, sourceMaxBytes)
	}
	for _, p := range paths {
		if err := checkSourcePath(p); err != nil {
			return ingestFiles{}, err
		}
		info, err := os.Stat(p)
		if err != nil {
			return ingestFiles{}, err
		}
		if !info.IsDir() {
			if err := add(p, filepath.Base(p)); err != nil {
				return ingestFiles{}, err
			}
			continue
		}
		if filepath.Dir(p) == p {
			return ingestFiles{}, errors.New("请选择需要导入的目录")
		}
		err = filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if strings.HasPrefix(d.Name(), ".") {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if err := isRegularEntry(path); err != nil {
				return err
			}
			if d.IsDir() || !ingestAllowed(path, contributionExt) {
				return nil
			}
			rel, err := filepath.Rel(filepath.Dir(p), path)
			if err != nil {
				return err
			}
			return add(path, filepath.ToSlash(rel))
		})
		if err != nil {
			return ingestFiles{}, err
		}
	}
	if len(f.files) == 0 {
		return ingestFiles{}, errors.New("未找到可导入的 ZIP、Markdown 或 JSONL 文件")
	}
	return f, nil
}

func (a *nativeApp) pickIngestFiles(title string, dir, multi bool, ext []string, done func(ingestFiles)) {
	opts := mygo.OpenDialogOptions{Title: title, Directory: dir, Multiple: multi}
	if !dir {
		opts.Filters = []mygo.FileFilter{{Name: "可用文件", Extensions: ext}}
	}
	paths, err := mygo.Dialog.Open(opts)
	if err != nil {
		a.fail(err)
		return
	}
	if len(paths) == 0 {
		return
	}
	if multi {
		a.ingestImportFiles(paths)
		return
	}
	path := paths[0]
	var f ingestFiles
	a.run("正在读取文件", func() error {
		if dir {
			var err error
			f, err = readRenderedUpload(path)
			return err
		}
		if !ingestAllowed(path, ext) {
			return errors.New("请选择指定格式的文件")
		}
		limit := sourceMaxBytes
		if slices.Contains(ext, "wiki") {
			limit = 100000
		}
		return f.add(path, "file", filepath.Base(path), limit)
	}, func() { done(f) })
}
