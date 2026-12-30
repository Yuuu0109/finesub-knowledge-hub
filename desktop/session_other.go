//go:build !windows

package main

import "errors"

func deviceSessionData([]byte, string, bool) ([]byte, error) {
	return nil, errors.New("此平台暂不支持加密保存登录状态")
}
