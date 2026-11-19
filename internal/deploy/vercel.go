// Package deploy 用 Vercel REST API（不依赖 vercel CLI / Node SDK）
// 一键部署并接管「1 个网关 + N 个节点」。
//
// 项目名是确定性的（带后缀，例如 kilo2api-gateway-xxx / kilo2api-node-1-xxx），
// 因此换设备、同一账号重复执行都是「发现并更新已有项目」，本地不保存任何状态。
package deploy

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
)

const (
	apiBase       = "https://api.vercel.com"
	projectPrefix = "kilo2api"
)

// Options 是一键部署参数。
type Options struct {
	Token     string
	TeamID    string
	NodeCount int
	APIKey    string
	BaseURL   string
	SourceDir string
	Prune     bool
	Out       io.Writer
}

type fileEntry struct {
	File string `json:"file"`
	Data string `json:"data"`
}

type project struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"createdAt"`
}

type envEntry struct {
	ID    string `json:"id"`
	Key   string `json:"key"`
	Value string `json:"value"`
}

type projectRecord struct {
	Name string `json:"name"`
	ID   string `json:"id"`
	URL  string `json:"url"`
}

type apiError struct {
	Status  int
	Message string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("Vercel API %d: %s", e.Status, e.Message)
}

type client struct {
	token  string
	teamID string
	http   *http.Client
}

type deployment struct {
	ID           string `json:"id"`
	URL          string `json:"url"`
	ReadyState   string `json:"readyState"`
	ErrorMessage string `json:"errorMessage"`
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
		return &apiError{Status: response.StatusCode, Message: strings.TrimSpace(string(payload))}
	}
	if out != nil && len(payload) > 0 {
		if err := json.Unmarshal(payload, out); err != nil {
			return err
		}
	}
	return nil
}

// Run 执行一键部署（幂等，本地无状态）：先部署 N 个节点，再部署网关并写入节点列表。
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

	api := newClient(options.Token, options.TeamID)

	name, found := discoverSuffix(ctx, api)
	if found {
		fmt.Fprintf(out, "发现已有部署: %s（接管并更新）\n", name)
	} else {
		name = randomHex(4)
		fmt.Fprintf(out, "未发现已有部署，使用随机项目名: %s\n", name)
	}
	gatewayName := fmt.Sprintf("%s-gateway-%s", projectPrefix, name)
	nodeName := func(index int) string {
		if index == 1 {
			return fmt.Sprintf("%s-node-%s", projectPrefix, name)
		}
		return fmt.Sprintf("%s-node-%s-%d", projectPrefix, name, index)
	}

	apiKey := options.APIKey
	if apiKey == "" {
		if existing, err := getProject(ctx, api, gatewayName); err == nil && existing != nil {
			if value := getEnvValue(ctx, api, existing.ID, "API_KEY"); value != "" {
				apiKey = value
			}
		}
	}
	if apiKey == "" {
		apiKey = "sk-" + randomHex(12)
	}

	files, err := collectFiles(options.SourceDir)
	if err != nil {
		return err
	}

	fmt.Fprintf(out, "项目名: %s / %s（重复执行会接管并更新）\n", gatewayName, nodeName(1))

	nodeRecords := make([]projectRecord, 0, options.NodeCount)
	for index := 1; index <= options.NodeCount; index++ {
		name := nodeName(index)
		fmt.Fprintf(out, "\n[%d/%d] 部署/更新节点 %s ...\n", index, options.NodeCount, name)
		record, err := deployProject(ctx, api, out, files, name, map[string]string{
			"MODE":              "node",
			"API_KEY":           apiKey,
			"KILO2API_BASE_URL": options.BaseURL,
		})
		if err != nil {
			return fmt.Errorf("部署节点 %s 失败: %w", name, err)
		}
		fmt.Fprintf(out, "  节点地址: %s （项目ID: %s）\n", record.URL, record.ID)
		nodeRecords = append(nodeRecords, record)
	}

	if err := reconcileNodes(ctx, api, out, name, options.Prune, nodeRecords); err != nil {
		return err
	}

	nodeURLs := make([]string, 0, len(nodeRecords))
	for _, record := range nodeRecords {
		nodeURLs = append(nodeURLs, record.URL)
	}
	fmt.Fprintf(out, "\n[网关] 部署/更新 %s ...\n", gatewayName)
	gatewayRecord, err := deployProject(ctx, api, out, files, gatewayName, map[string]string{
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
	fmt.Fprintf(out, "网关: %s （项目ID: %s）\n", gatewayRecord.URL, gatewayRecord.ID)
	fmt.Fprintln(out, "节点:")
	for index, record := range nodeRecords {
		fmt.Fprintf(out, "  %d) %s （项目ID: %s）\n", index+1, record.URL, record.ID)
	}
	fmt.Fprintf(out, "API Key: %s\n", apiKey)
	fmt.Fprintf(out, "使用: base_url=%s/v1  api_key=%s\n", gatewayRecord.URL, apiKey)
	return nil
}

// discoverSuffix 通过列出已有项目发现上一次部署的随机后缀（本地不保存状态）。
func discoverSuffix(ctx context.Context, api *client) (string, bool) {
	projects, err := listProjects(ctx, api)
	if err != nil {
		return "", false
	}
	pattern := regexp.MustCompile("^" + regexp.QuoteMeta(projectPrefix) + `-gateway-(.+)$`)
	best := ""
	var newest int64
	for _, item := range projects {
		match := pattern.FindStringSubmatch(item.Name)
		if match == nil {
			continue
		}
		if match[1] != "" && item.CreatedAt >= newest {
			best = match[1]
			newest = item.CreatedAt
		}
	}
	return best, best != ""
}

// reconcileNodes 发现同后缀的历史节点项目：超出 N 的提示或删除（-prune）。
func reconcileNodes(ctx context.Context, api *client, out io.Writer, suffix string, prune bool, keep []projectRecord) error {
	existing, err := listProjects(ctx, api)
	if err != nil {
		return nil
	}
	pattern := regexp.MustCompile("^" + regexp.QuoteMeta(projectPrefix) + `-node-` + regexp.QuoteMeta(suffix) + `(?:-\d+)?$`)
	keepNames := map[string]bool{}
	for _, record := range keep {
		keepNames[record.Name] = true
	}
	matched := make([]project, 0)
	for _, item := range existing {
		if pattern.MatchString(item.Name) {
			matched = append(matched, item)
		}
	}
	sort.Slice(matched, func(i, j int) bool { return matched[i].Name < matched[j].Name })
	for _, item := range matched {
		if keepNames[item.Name] {
			continue
		}
		if prune {
			if err := api.request(ctx, http.MethodDelete, "/v9/projects/"+url.PathEscape(item.ID), nil, nil); err != nil {
				fmt.Fprintf(out, "  删除多余节点 %s 失败: %v\n", item.Name, err)
			} else {
				fmt.Fprintf(out, "  已删除多余节点 %s\n", item.Name)
			}
		} else {
			fmt.Fprintf(out, "  提示: 存在多余节点 %s（未删除，加 -prune 可删除）\n", item.Name)
		}
	}
	return nil
}

func deployProject(ctx context.Context, api *client, out io.Writer, files []fileEntry, name string, env map[string]string) (projectRecord, error) {
	projectID, err := ensureProject(ctx, api, name)
	if err != nil {
		return projectRecord{}, err
	}
	for key, value := range env {
		if value == "" {
			continue
		}
		if err := upsertEnv(ctx, api, projectID, key, value); err != nil {
			fmt.Fprintf(out, "  设置环境变量 %s 失败: %v\n", key, err)
		}
	}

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
		return projectRecord{}, err
	}
	fmt.Fprintf(out, "  部署已创建 %s，等待构建...\n", created.ID)

	ready := waitReady(ctx, api, created.ID, 20*time.Minute)
	if ready.ReadyState != "READY" {
		return projectRecord{}, fmt.Errorf("构建未成功: state=%s error=%s", ready.ReadyState, ready.ErrorMessage)
	}
	return projectRecord{Name: name, ID: projectID, URL: fmt.Sprintf("https://%s.vercel.app", name)}, nil
}

func ensureProject(ctx context.Context, api *client, name string) (string, error) {
	existing, err := getProject(ctx, api, name)
	if err != nil {
		return "", err
	}
	if existing != nil {
		return existing.ID, nil
	}
	_ = api.request(ctx, http.MethodPost, "/v11/projects", map[string]any{"name": name, "framework": nil}, nil)
	created, err := getProject(ctx, api, name)
	if err != nil {
		return "", err
	}
	if created == nil {
		return "", fmt.Errorf("项目 %s 创建后仍查不到", name)
	}
	return created.ID, nil
}

func getProject(ctx context.Context, api *client, name string) (*project, error) {
	var item project
	err := api.request(ctx, http.MethodGet, "/v9/projects/"+url.PathEscape(name), nil, &item)
	if err != nil {
		var apiErr *apiError
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
			return nil, nil
		}
		return nil, err
	}
	return &item, nil
}

func listProjects(ctx context.Context, api *client) ([]project, error) {
	var response struct {
		Projects []project `json:"projects"`
	}
	if err := api.request(ctx, http.MethodGet, "/v9/projects?limit=100", nil, &response); err != nil {
		return nil, err
	}
	return response.Projects, nil
}

func getEnvValue(ctx context.Context, api *client, projectID, key string) string {
	var response struct {
		Envs []envEntry `json:"envs"`
	}
	if err := api.request(ctx, http.MethodGet, "/v9/projects/"+url.PathEscape(projectID)+"/env?decrypt=false", nil, &response); err != nil {
		return ""
	}
	for _, entry := range response.Envs {
		if entry.Key == key {
			return entry.Value
		}
	}
	return ""
}

func upsertEnv(ctx context.Context, api *client, projectID, key, value string) error {
	var response struct {
		Envs []envEntry `json:"envs"`
	}
	if err := api.request(ctx, http.MethodGet, "/v9/projects/"+url.PathEscape(projectID)+"/env?decrypt=false", nil, &response); err == nil {
		for _, entry := range response.Envs {
			if entry.Key == key {
				return api.request(ctx, http.MethodPatch, "/v9/projects/"+url.PathEscape(projectID)+"/env/"+url.PathEscape(entry.ID), map[string]any{"value": value}, nil)
			}
		}
	}
	body := map[string]any{"key": key, "value": value, "type": "plain", "target": []string{"production", "preview", "development"}}
	return api.request(ctx, http.MethodPost, "/v10/projects/"+url.PathEscape(projectID)+"/env", body, nil)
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

// collectFiles 读取部署所需的最小源码集合。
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

func sanitize(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	var builder strings.Builder
	for _, char := range value {
		if (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') {
			builder.WriteRune(char)
		} else if char == '-' || char == '_' || char == '.' {
			builder.WriteRune('-')
		}
	}
	return strings.Trim(builder.String(), "-")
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
