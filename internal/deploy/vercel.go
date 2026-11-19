// Package deploy 用 Vercel REST API（不依赖 vercel CLI / Node SDK）
// 一键部署「1 个网关 + N 个节点」。每个项目都是同一个仓库源码，
// 只靠环境变量 MODE=gateway/node 区分角色。
package deploy

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const apiBase = "https://api.vercel.com"

// Options 是一键部署参数。
type Options struct {
	Token      string
	TeamID     string
	NodeCount  int
	APIKey     string
	BaseURL    string
	SourceDir  string
	ProjectFmt string // 项目名前缀，默认 kilo2api
	Out        io.Writer
}

type fileEntry struct {
	File string `json:"file"`
	Data string `json:"data"`
}

type client struct {
	token  string
	teamID string
	http   *http.Client
}

func newClient(token, teamID string) *client {
	return &client{token: token, teamID: teamID, http: &http.Client{Timeout: 60 * time.Second}}
}

func (c *client) request(ctx context.Context, method, path string, body any, out any) error {
	endpoint := apiBase + path
	if c.teamID != "" {
		separator := "?"
		if strings.Contains(path, "?") {
			separator = "&"
		}
		endpoint += separator + "teamId=" + url.QueryEscape(c.teamID)
	}
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("Content-Type", "application/json")
	response, err := c.http.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	payload, _ := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("Vercel API %s %s -> %d: %s", method, path, response.StatusCode, strings.TrimSpace(string(payload)))
	}
	if out != nil && len(payload) > 0 {
		if err := json.Unmarshal(payload, out); err != nil {
			return err
		}
	}
	return nil
}

type deployment struct {
	ID           string `json:"id"`
	URL          string `json:"url"`
	ReadyState   string `json:"readyState"`
	ErrorMessage string `json:"errorMessage"`
}

// Run 执行一键部署：先部署 N 个节点，再部署网关（节点列表写入网关 NODES）。
func Run(ctx context.Context, options Options) error {
	out := options.Out
	if out == nil {
		out = os.Stdout
	}
	if options.Token == "" {
		return fmt.Errorf("缺少 Vercel token")
	}
	if options.NodeCount <= 0 {
		options.NodeCount = 1
	}
	if options.SourceDir == "" {
		options.SourceDir = "."
	}
	if options.ProjectFmt == "" {
		options.ProjectFmt = "kilo2api"
	}
	apiKey := options.APIKey
	if apiKey == "" {
		apiKey = "sk-" + randomHex(12)
	}

	files, err := collectFiles(options.SourceDir)
	if err != nil {
		return err
	}
	api := newClient(options.Token, options.TeamID)

	var user struct {
		User struct {
			Username string `json:"username"`
			Email    string `json:"email"`
		} `json:"user"`
	}
	if err := api.request(ctx, http.MethodGet, "/v2/user", nil, &user); err == nil && user.User.Username != "" {
		fmt.Fprintf(out, "Vercel 账号: %s\n", user.User.Username)
	}

	nodeURLs := make([]string, 0, options.NodeCount)
	for index := 1; index <= options.NodeCount; index++ {
		name := fmt.Sprintf("%s-node-%d", options.ProjectFmt, index)
		fmt.Fprintf(out, "\n[%d/%d] 部署节点 %s ...\n", index, options.NodeCount, name)
		deployedURL, alias, err := deployProject(ctx, api, out, files, name, map[string]string{
			"MODE":              "node",
			"API_KEY":           apiKey,
			"KILO2API_BASE_URL": options.BaseURL,
		})
		if err != nil {
			return fmt.Errorf("部署节点 %s 失败: %w", name, err)
		}
		fmt.Fprintf(out, "  节点地址: %s （部署: %s）\n", alias, deployedURL)
		nodeURLs = append(nodeURLs, alias)
	}

	gatewayName := options.ProjectFmt + "-gateway"
	fmt.Fprintf(out, "\n[网关] 部署 %s ...\n", gatewayName)
	deployedURL, alias, err := deployProject(ctx, api, out, files, gatewayName, map[string]string{
		"MODE":              "gateway",
		"API_KEY":           apiKey,
		"NODE_API_KEY":      apiKey,
		"NODES":             strings.Join(nodeURLs, ","),
		"KILO2API_BASE_URL": options.BaseURL,
	})
	if err != nil {
		return fmt.Errorf("部署网关失败: %w", err)
	}

	fmt.Fprintln(out, "\n================ 部署完成 ================")
	fmt.Fprintf(out, "网关: %s  （部署: %s）\n", alias, deployedURL)
	fmt.Fprintln(out, "节点:")
	for index, nodeURL := range nodeURLs {
		fmt.Fprintf(out, "  %d) %s\n", index+1, nodeURL)
	}
	fmt.Fprintf(out, "API Key: %s\n", apiKey)
	fmt.Fprintf(out, "使用: base_url=%s/v1  api_key=%s\n", alias, apiKey)
	return nil
}

func deployProject(ctx context.Context, api *client, out io.Writer, files []fileEntry, name string, env map[string]string) (string, string, error) {
	// 1) 确保项目存在（已存在则忽略 409）。
	_ = api.request(ctx, http.MethodPost, "/v11/projects", map[string]any{"name": name, "framework": nil}, nil)

	// 2) 写入环境变量（已存在则忽略 409）。
	for key, value := range env {
		if value == "" && key != "DEBUG" {
			continue
		}
		body := map[string]any{
			"key":    key,
			"value":  value,
			"type":   "encrypted",
			"target": []string{"production", "preview", "development"},
		}
		_ = api.request(ctx, http.MethodPost, "/v10/projects/"+url.PathEscape(name)+"/env", body, nil)
	}

	// 3) 用内联文件创建生产部署。构建走 vercel.json / Makefile 的 build-vercel。
	body := map[string]any{
		"name":    name,
		"project": name,
		"target":  "production",
		"files":   files,
		"projectSettings": map[string]any{
			"buildCommand":    "make build-vercel",
			"outputDirectory": "public",
			"framework":       nil,
		},
	}
	var created deployment
	if err := api.request(ctx, http.MethodPost, "/v13/deployments?forceNew=1", body, &created); err != nil {
		return "", "", err
	}
	fmt.Fprintf(out, "  部署已创建 %s，等待构建...\n", created.ID)

	ready := waitReady(ctx, api, created.ID, 20*time.Minute)
	if ready.ReadyState != "READY" {
		return "", "", fmt.Errorf("构建未成功: state=%s error=%s", ready.ReadyState, ready.ErrorMessage)
	}
	deployedURL := "https://" + ready.URL
	alias := fmt.Sprintf("https://%s.vercel.app", name)
	return deployedURL, alias, nil
}

func waitReady(ctx context.Context, api *client, id string, timeout time.Duration) deployment {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var current deployment
		if err := api.request(ctx, http.MethodGet, "/v13/deployments/"+url.PathEscape(id), nil, &current); err == nil {
			switch current.ReadyState {
			case "READY", "ERROR", "CANCELED":
				return current
			}
		}
		select {
		case <-ctx.Done():
			return deployment{ReadyState: "CANCELED"}
		case <-time.After(3 * time.Second):
		}
	}
	return deployment{ReadyState: "TIMEOUT", ErrorMessage: "等待 Vercel 构建超时"}
}

// collectFiles 读取部署所需的最小源码集合（Go 核心 + Node 薄层 + 构建文件）。
func collectFiles(root string) ([]fileEntry, error) {
	base := []string{"go.mod", "go.sum", "Makefile", "vercel.json", "api/index.js"}
	files := make([]fileEntry, 0, 32)
	add := func(relative string) error {
		full := filepath.Join(root, filepath.FromSlash(relative))
		data, err := os.ReadFile(full)
		if err != nil {
			return err
		}
		files = append(files, fileEntry{File: relative, Data: string(data)})
		return nil
	}
	for _, relative := range base {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(relative))); err != nil {
			return nil, fmt.Errorf("部署源码不完整，缺少 %s（请在仓库根目录运行）", relative)
		}
		if err := add(relative); err != nil {
			return nil, err
		}
	}
	for _, dir := range []string{"cmd", "internal"} {
		walkErr := filepath.Walk(filepath.Join(root, dir), func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if info.IsDir() || !strings.HasSuffix(path, ".go") {
				return nil
			}
			relative, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			return add(filepath.ToSlash(relative))
		})
		if walkErr != nil {
			return nil, walkErr
		}
	}
	return files, nil
}

func randomHex(bytes int) string {
	buf := make([]byte, bytes)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

// PromptToken 打印获取 token 的地址并打开浏览器，然后从 stdin 读取 token。
func PromptToken(out io.Writer, in io.Reader) string {
	const tokenURL = "https://vercel.com/account/tokens"
	fmt.Fprintln(out, "需要 Vercel 授权：请到下面页面创建一个 Access Token（可只给目标项目的权限）：")
	fmt.Fprintln(out, "  "+tokenURL)
	openBrowser(tokenURL)
	fmt.Fprint(out, "粘贴 Vercel Token 后回车: ")
	var token string
	_, _ = fmt.Fscan(in, &token)
	return strings.TrimSpace(token)
}

func openBrowser(target string) {
	var command *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		command = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	case "darwin":
		command = exec.Command("open", target)
	default:
		command = exec.Command("xdg-open", target)
	}
	_ = command.Start()
}
