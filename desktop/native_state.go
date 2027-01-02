package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Native drafts and positions live outside the profile's legacy browsing data.
// Seal the key and payload together. A damaged or moved record must never be
// mistaken for a missing draft and overwritten on the next keystroke.
type nativeRecord struct {
	Key   string
	Value json.RawMessage
}

const stateScope = "native-state-v1"

var stateMu sync.Mutex

func stateDirectory() (string, error) {
	cfg, err := localConfigPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(cfg), stateScope), nil
}
func recordName(key string) string { return sha256Hex([]byte(key)) + ".dat" }
func decodeRecord(data []byte, name string) (nativeRecord, error) {
	if len(data) == 0 {
		return nativeRecord{}, errors.New("保存的编辑数据为空")
	}
	cleartext, err := deviceSessionData(data, stateScope, false)
	if err != nil {
		return nativeRecord{}, fmt.Errorf("无法解密编辑数据：%w", err)
	}
	defer clear(cleartext)
	var r nativeRecord
	if err = json.Unmarshal(cleartext, &r); err != nil || r.Key == "" || len(r.Value) == 0 || recordName(r.Key) != name {
		return nativeRecord{}, errors.New("编辑数据损坏，请保留原文件")
	}
	return r, nil
}
func loadRecord(dir, key string) (json.RawMessage, error) {
	name := recordName(key)
	b, err := os.ReadFile(filepath.Join(dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r, err := decodeRecord(b, name)
	if err == nil && r.Key != key {
		return nil, errors.New("编辑记录不匹配")
	}
	return r.Value, err
}
func (a *nativeApp) readState(key string, out any) error {
	dir, err := stateDirectory()
	if err != nil {
		return err
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	raw, err := loadRecord(dir, key)
	if err != nil || raw == nil {
		return err
	}
	return json.Unmarshal(raw, out)
}
func (a *nativeApp) stateKeys(prefix string) ([]string, error) {
	dir, err := stateDirectory()
	if err != nil {
		return nil, err
	}
	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var keys []string
	for _, f := range files {
		if !f.Type().IsRegular() || filepath.Ext(f.Name()) != ".dat" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		record, err := decodeRecord(data, f.Name())
		if err != nil {
			continue
		} // Isolate unreadable records. Direct access still returns the error.
		if strings.HasPrefix(record.Key, prefix) {
			keys = append(keys, record.Key)
		}
	}
	sort.Strings(keys)
	return keys, nil
}

func (a *nativeApp) writeState(key string, value any) error { return putState(key, nil, value, false) }
func (a *nativeApp) swapState(key string, oldValue, newValue any) error {
	return putState(key, oldValue, newValue, true)
}

// Consume a saved route under the same lock as normal state writes so that
// two processes started together cannot both restore a private document.
func takeUpdateRoute() (resumeRoute, error) {
	var r resumeRoute
	dir, err := stateDirectory()
	if err != nil {
		return r, err
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	if _, err = os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	unlock, err := acquireLockFile(filepath.Join(dir, "write.lock"))
	if err != nil {
		return r, err
	}
	defer unlock()
	data, err := loadRecord(dir, updateRouteKey)
	if err != nil || data == nil {
		return r, err
	}
	if err = json.Unmarshal(data, &r); err != nil {
		return r, err
	}
	return r, os.Remove(filepath.Join(dir, recordName(updateRouteKey)))
}

func putState(key string, oldValue, value any, compare bool) error {
	if key == "" {
		return errors.New("缺少编辑记录标识")
	}
	dir, err := stateDirectory()
	if err != nil {
		return err
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	unlock, err := acquireLockFile(filepath.Join(dir, "write.lock"))
	if err != nil {
		return fmt.Errorf("无法锁定编辑记录：%w", err)
	}
	defer unlock()
	current, err := loadRecord(dir, key)
	if err != nil {
		return err
	}
	if current == nil {
		current = json.RawMessage("null")
	}
	next, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if bytes.Equal(current, next) {
		return nil
	}
	if compare {
		previous, err := json.Marshal(oldValue)
		if err != nil {
			return err
		}
		if !bytes.Equal(current, previous) {
			return errors.New("草稿在另一个窗口中已更改，已阻止覆盖")
		}
	}
	name := recordName(key)
	dest := filepath.Join(dir, name)
	if string(next) == "null" {
		return os.Remove(dest)
	}
	raw, err := json.Marshal(nativeRecord{key, next})
	if err != nil {
		return err
	}
	defer clear(raw)
	sealed, err := deviceSessionData(raw, stateScope, true)
	if err != nil {
		return err
	}
	r, err := decodeRecord(sealed, name)
	if err != nil || !bytes.Equal(r.Value, next) {
		return errors.New("无法校验编辑数据，原草稿已保留")
	}
	return writePrivateFile(dest, sealed)
}
