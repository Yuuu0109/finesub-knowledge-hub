package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Use the saved provider's existing isolated transport. The editor and merge
// runner have different prompts and response schemas, never interchangeable.
func invokeEditorPrompt(ctx context.Context, cfg LocalLLMConfig, prompt string) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	invoker, err := buildLLMInvoker(cfg, false)
	if err != nil {
		return nil, err
	}
	var text string
	switch v := invoker.(type) {
	case *codexCLIInvoker:
		text, err = v.runPrompt(ctx, prompt)
		if err == nil {
			text, err = codexAgentMessage(text)
		}
	case *agyCLIInvoker:
		text, err = v.runPrompt(ctx, prompt)
	case *httpAPIInvoker:
		text, err = v.callText(ctx, "按用户提供的 FineSub 词条模板整理材料，只返回一个 JSON 对象。", prompt, 0)
	default:
		return nil, errors.New("当前模型不支持生成词条")
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		// Provider bodies and CLI diagnostics can echo the input or credentials.
		var response *modelHTTPError
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			return nil, errors.New("模型生成超时，请重试或调高本机超时时间")
		case errors.As(err, &response):
			return nil, fmt.Errorf("模型接口返回 HTTP %d，请检查本机模型配置", response.status)
		default:
			return nil, errors.New("模型调用失败，请在「设置 → 本机模型」中检查模型和连接")
		}
	}
	return parseEditorResponse(text)
}

func parseEditorResponse(text string) (map[string]any, error) {
	text = strings.TrimSpace(text)
	if match := jsonFenceRe.FindStringSubmatch(text); len(match) == 2 && match[0] == text {
		text = match[1]
	}
	var result map[string]any
	if json.Unmarshal([]byte(text), &result) != nil || result == nil {
		return nil, errors.New("模型未返回完整的 JSON 对象，请重新生成")
	}
	return result, nil
}
