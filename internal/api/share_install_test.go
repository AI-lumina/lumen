package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lumen/internal/db"
	"lumen/internal/share"
)

// 分享 S3 安装面：install/uninstall 指令、指令状态、版本定义、SKILL.md 预览、
// 归档下载、安装上报（设计文档 §6、§8、§12 可见性矩阵）。

// privManifest 是 private 分享用的 skill 清单（内容 "priv"，与 demo 不同源）。
func privManifest() share.SkillManifest {
	return share.SkillManifest{
		Name: "priv", Description: "p",
		Files: []share.SkillFile{{Path: "SKILL.md", SHA256: shaHexTest("priv"), Size: 4, Executable: false}},
	}
}

// uploadSkillDraft 打包单文件 SKILL.md 的草稿并上传（任意名字与内容），
// 返回 (状态码, 响应体)。包字节由 BuildArchive 规范化决定，测试要归档原文时
// 用同样的文件集重跑 BuildArchive 即可（确定性输出）。
func uploadSkillDraft(t *testing.T, tsrv *httptest.Server, token, draftID, name string, body []byte) (int, string) {
	t.Helper()
	manifest := share.SkillManifest{
		Name: name, Description: "d",
		Files: []share.SkillFile{{Path: "SKILL.md", SHA256: shaHexTest(string(body)), Size: int64(len(body)), Executable: false}},
	}
	def, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	arch, err := share.BuildArchive(map[string][]byte{"SKILL.md": body}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range map[string]string{
		"kind":       share.KindSkill,
		"name":       name,
		"contentSha": manifest.ContentSHA(),
		"definition": string(def),
		"secrets":    `[]`,
		"size":       fmt.Sprint(len(body)),
		"fileCount":  "1",
		"archiveSha": shaHexTest(string(arch)),
	} {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	fw, err := mw.CreateFormFile("archive", "archive.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(arch); err != nil {
		t.Fatal(err)
	}
	mw.Close()
	return uploadDraftRaw(t, tsrv, token, draftID, &buf, mw.FormDataContentType())
}

// publishDraft 以给定可见性发布草稿，返回状态码。
func publishDraft(t *testing.T, tsrv *httptest.Server, token, draftID, visibility string) int {
	t.Helper()
	pub, _ := json.Marshal(map[string]string{"visibility": visibility})
	req, _ := http.NewRequest("POST", tsrv.URL+"/api/shares/drafts/"+draftID+"/publish", bytes.NewReader(pub))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

// prepareKind 对（设备, kind, 条目）开分享草稿，返回 draft id（prepare 的
// itemKey 必须已在设备清单里）。
func prepareKind(t *testing.T, tsrv *httptest.Server, token, kind, deviceID, itemKey string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"kind": kind, "deviceId": deviceID, "itemKey": itemKey})
	req, _ := http.NewRequest("POST", tsrv.URL+"/api/shares/prepare", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		DraftID string `json:"draftId"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if resp.StatusCode != 200 || out.DraftID == "" {
		t.Fatalf("prepare %s %s = %d", kind, itemKey, resp.StatusCode)
	}
	return out.DraftID
}

// findShareID 从 GET /api/shares 里按 kind+name 找分享 id（调用者对它可见）。
func findShareID(t *testing.T, tsrv *httptest.Server, token, kind, name string) string {
	t.Helper()
	code, raw := jsonRequest(t, tsrv, http.MethodGet, "Bearer "+token, "/api/shares?kind="+kind, nil)
	if code != 200 {
		t.Fatalf("list shares = %d %s", code, raw)
	}
	list := decode[struct {
		Shares []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"shares"`
	}](t, raw)
	for _, s := range list.Shares {
		if s.Name == name {
			return s.ID
		}
	}
	t.Fatalf("share %s/%s not found", kind, name)
	return ""
}

// setupInstalledShare 发布 alice 的 team demo skill，返回 (share id, 归档字节)。
func setupInstalledShare(t *testing.T, tsrv *httptest.Server, env *shareAPIEnv) (string, []byte) {
	t.Helper()
	hello := []byte("hello")
	draftID := prepareKind(t, tsrv, env.userToken, share.KindSkill, env.deviceID, "C:\\u\\skills\\demo")
	if st, resp := uploadSkillDraft(t, tsrv, env.userToken, draftID, "demo", hello); st != 200 {
		t.Fatalf("upload demo = %d %s", st, resp)
	}
	if st := publishDraft(t, tsrv, env.userToken, draftID, "team"); st != 200 {
		t.Fatalf("publish demo = %d", st)
	}
	arch, err := share.BuildArchive(map[string][]byte{"SKILL.md": hello}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return findShareID(t, tsrv, env.userToken, share.KindSkill, "demo"), arch
}

// setupPrivateShare 发布 alice 的 private skill（priv），返回 share id。
func setupPrivateShare(t *testing.T, tsrv *httptest.Server, env *shareAPIEnv) string {
	t.Helper()
	pm := privManifest()
	rep := share.CatalogReport{
		Skills: []share.CatalogItem{
			{Key: "C:\\u\\skills\\priv", Name: "priv", ContentSHA: pm.ContentSHA(), Agents: []string{share.AgentClaude}},
		},
		MCPs: []share.CatalogItem{},
	}
	if err := putCatalogBody(t, tsrv.URL, env.userToken, rep); err != nil {
		t.Fatal(err)
	}
	draftID := prepareKind(t, tsrv, env.userToken, share.KindSkill, env.deviceID, "C:\\u\\skills\\priv")
	if st, resp := uploadSkillDraft(t, tsrv, env.userToken, draftID, "priv", []byte("priv")); st != 200 {
		t.Fatalf("upload priv = %d %s", st, resp)
	}
	if st := publishDraft(t, tsrv, env.userToken, draftID, "private"); st != 200 {
		t.Fatalf("publish priv = %d", st)
	}
	return findShareID(t, tsrv, env.userToken, share.KindSkill, "priv")
}

// mcpGitHubSpec 是测试 MCP 的中立定义：env 值是 GITHUB_TOKEN 的密钥槽引用。
func mcpGitHubSpec() share.MCPSpec {
	return share.MCPSpec{
		Name: "github", Transport: share.TransportStdio, Command: "npx",
		Args: []string{"-y", "server-github"},
		Env:  map[string]string{"GITHUB_TOKEN": "{{lumen-secret:GITHUB_TOKEN}}"},
	}
}

// setupMCPShare 发布 alice 的 team MCP（github，带一个密钥槽），返回 share id。
func setupMCPShare(t *testing.T, tsrv *httptest.Server, env *shareAPIEnv) string {
	t.Helper()
	spec := mcpGitHubSpec()
	def, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	rep := share.CatalogReport{
		Skills: []share.CatalogItem{},
		MCPs: []share.CatalogItem{{
			Key: "claude/github", Name: "github", ContentSHA: spec.ContentSHA(),
			Agents: []string{share.AgentClaude}, Transport: share.TransportStdio,
			Command: "npx", Secrets: []string{"GITHUB_TOKEN"},
		}},
	}
	if err := putCatalogBody(t, tsrv.URL, env.userToken, rep); err != nil {
		t.Fatal(err)
	}
	draftID := prepareKind(t, tsrv, env.userToken, share.KindMCP, env.deviceID, "claude/github")
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range map[string]string{
		"kind":       share.KindMCP,
		"name":       "github",
		"contentSha": spec.ContentSHA(),
		"definition": string(def),
		"secrets":    `["GITHUB_TOKEN"]`,
	} {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	mw.Close()
	if st, resp := uploadDraftRaw(t, tsrv, env.userToken, draftID, &buf, mw.FormDataContentType()); st != 200 {
		t.Fatalf("upload mcp = %d %s", st, resp)
	}
	if st := publishDraft(t, tsrv, env.userToken, draftID, "team"); st != 200 {
		t.Fatalf("publish mcp = %d", st)
	}
	return findShareID(t, tsrv, env.userToken, share.KindMCP, "github")
}

// loginCookie 登录并返回 lumen_session cookie（网页会话）。
func loginCookie(t *testing.T, ts *httptest.Server, username, password string) *http.Cookie {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"username": username, "password": password})
	resp, err := http.Post(ts.URL+"/api/auth/password/login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	for _, c := range resp.Cookies() {
		if c.Name == "lumen_session" {
			return c
		}
	}
	t.Fatal("login did not set lumen_session cookie")
	return nil
}

// TestInstallJobVisibilityMatrix 是 §12 承诺的安装指令可见性矩阵（7 条）。
func TestInstallJobVisibilityMatrix(t *testing.T) {
	_, tsrv, env := newShareEnv(t)
	teamID, _ := setupInstalledShare(t, tsrv, env)
	privID := setupPrivateShare(t, tsrv, env)
	bobDev := registerDevice(t, tsrv, env.otherToken, "bob-dev2")

	// 1) bob 对 alice 的 team 分享建 install → 200，指令带当前版本号
	code, body := jsonRequest(t, tsrv, http.MethodPost, "Bearer "+env.otherToken,
		"/api/shares/skill/"+teamID+"/install", map[string]string{"deviceId": bobDev})
	if code != 200 {
		t.Fatalf("bob install team = %d %s, want 200", code, body)
	}
	inst := decode[struct {
		JobID   string `json:"jobId"`
		Version int    `json:"version"`
	}](t, body)
	if inst.JobID == "" || inst.Version != 1 {
		t.Fatalf("install resp = %s", body)
	}

	// 请求体不合格：坏 JSON 与缺 deviceId 都 400
	if code, _ := jsonRequest(t, tsrv, http.MethodPost, "Bearer "+env.otherToken,
		"/api/shares/skill/"+teamID+"/install", map[string]string{}); code != 400 {
		t.Errorf("install without deviceId = %d, want 400", code)
	}

	// 2) alice 把 shared 关掉 → bob 再建 install → 404（不泄露存在性）
	if code, b := jsonRequest(t, tsrv, http.MethodPut, "Bearer "+env.userToken,
		"/api/shares/skill/"+teamID, map[string]any{"shared": false}); code != 200 {
		t.Fatalf("toggle off = %d %s", code, b)
	}
	if code, _ := jsonRequest(t, tsrv, http.MethodPost, "Bearer "+env.otherToken,
		"/api/shares/skill/"+teamID+"/install", map[string]string{"deviceId": bobDev}); code != 404 {
		t.Errorf("install after revoke = %d, want 404", code)
	}

	// 3) bob 对 alice 的 private 分享建 install → 404
	if code, _ := jsonRequest(t, tsrv, http.MethodPost, "Bearer "+env.otherToken,
		"/api/shares/skill/"+privID+"/install", map[string]string{"deviceId": bobDev}); code != 404 {
		t.Errorf("install private = %d, want 404", code)
	}

	// 4) bob 对 alice 的设备建 install → 404（设备属于别人）
	if code, _ := jsonRequest(t, tsrv, http.MethodPost, "Bearer "+env.otherToken,
		"/api/shares/skill/"+teamID+"/install", map[string]string{"deviceId": env.deviceID}); code != 404 {
		t.Errorf("install on foreign device = %d, want 404", code)
	}

	// 5) uninstall 对 shared=0 的分享仍然 200（§6：撤回之后也要能卸载）
	code, body = jsonRequest(t, tsrv, http.MethodPost, "Bearer "+env.otherToken,
		"/api/shares/skill/"+teamID+"/uninstall", map[string]string{"deviceId": bobDev})
	if code != 200 {
		t.Fatalf("uninstall after revoke = %d %s, want 200", code, body)
	}
	un := decode[struct {
		JobID string `json:"jobId"`
	}](t, body)
	if un.JobID == "" || un.JobID == inst.JobID {
		t.Fatalf("uninstall resp = %s", body)
	}

	// 6) GET /api/jobs/{id}：bob 建的指令 alice 读 → 404；bob 读 → 200 且字段对
	if code, _, _ := authedDo(t, tsrv, "GET", env.userToken, "/api/jobs/"+inst.JobID); code != 404 {
		t.Errorf("alice reads bob job = %d, want 404", code)
	}
	code, body, _ = authedDo(t, tsrv, "GET", env.otherToken, "/api/jobs/"+inst.JobID)
	if code != 200 {
		t.Fatalf("bob reads own job = %d %s", code, body)
	}
	job := decode[share.DeviceJobStatus](t, body)
	if job.ID != inst.JobID || job.Kind != "install" || job.ShareID != teamID || job.State != "pending" {
		t.Fatalf("job status = %+v", job)
	}

	// 7) 持 cookie（登录会话）调设备端点 GET /api/device/jobs → 401
	cookie := loginCookie(t, tsrv, "bob", testUserPassword)
	if code, _ := jsonRequest(t, tsrv, http.MethodGet, "cookie "+cookie.Value, "/api/device/jobs", nil); code != 401 {
		t.Errorf("cookie on device jobs = %d, want 401", code)
	}
}

// TestDeviceArchiveAccess 归档下载（dev 组）的可见性：可见者拿到发布的字节，
// 不可见分享、坏 kind、cookie 会话一律拒。
func TestDeviceArchiveAccess(t *testing.T) {
	_, tsrv, env := newShareEnv(t)
	teamID, arch := setupInstalledShare(t, tsrv, env)
	privID := setupPrivateShare(t, tsrv, env)

	// bob 的设备 token 下载 team skill 归档 → 200，字节等于发布上传的归档
	code, body, hdr := authedDo(t, tsrv, "GET", env.otherToken, "/api/shares/skill/"+teamID+"/versions/1/archive")
	if code != 200 {
		t.Fatalf("archive = %d, want 200", code)
	}
	if !bytes.Equal(body, arch) {
		t.Fatalf("archive bytes differ: got %d bytes, want %d", len(body), len(arch))
	}
	if hdr.Get("X-Content-SHA") != shaHexTest(string(arch)) {
		t.Errorf("X-Content-SHA = %q", hdr.Get("X-Content-SHA"))
	}
	if hdr.Get("Content-Disposition") != "attachment" {
		t.Errorf("Content-Disposition = %q, want attachment", hdr.Get("Content-Disposition"))
	}

	// alice 的 private 分享 → bob 404
	if code, _, _ = authedDo(t, tsrv, "GET", env.otherToken, "/api/shares/skill/"+privID+"/versions/1/archive"); code != 404 {
		t.Errorf("private archive = %d, want 404", code)
	}
	// 坏 kind：只有 skill 有归档
	if code, _, _ = authedDo(t, tsrv, "GET", env.otherToken, "/api/shares/mcp/"+teamID+"/versions/1/archive"); code != 404 {
		t.Errorf("mcp archive = %d, want 404", code)
	}
	// 不存在的版本
	if code, _, _ = authedDo(t, tsrv, "GET", env.otherToken, "/api/shares/skill/"+teamID+"/versions/9/archive"); code != 404 {
		t.Errorf("missing version archive = %d, want 404", code)
	}
	// 不带 Bearer（cookie only）→ 401
	cookie := loginCookie(t, tsrv, "bob", testUserPassword)
	if code, _ := jsonRequest(t, tsrv, http.MethodGet, "cookie "+cookie.Value,
		"/api/shares/skill/"+teamID+"/versions/1/archive", nil); code != 401 {
		t.Errorf("cookie archive = %d, want 401", code)
	}
}

// TestDeviceInstallsReport 安装状态全量上报：合法行进库并出现在 GET /api/shares
// 的 installs（带 deviceName）；非法行 400 整批拒绝；未知与不可见分享不出现。
func TestDeviceInstallsReport(t *testing.T) {
	_, tsrv, env := newShareEnv(t)
	teamID, _ := setupInstalledShare(t, tsrv, env)
	bobDev := registerDevice(t, tsrv, env.otherToken, "bob-dev2")

	// 合法上报（含一条未知 share_id，应被丢弃）→ 200
	rep := []share.InstallReport{
		{ShareID: teamID, Version: 1, State: "ok", Agents: []string{"claude", "codex"}},
		{ShareID: "no-such-share", Version: 1, State: "ok", Agents: []string{"claude"}},
	}
	if code, body := jsonRequest(t, tsrv, http.MethodPut, "Bearer "+env.otherToken, "/api/device/installs", rep); code != 200 {
		t.Fatalf("installs report = %d %s, want 200", code, body)
	}

	// bob 的 GET /api/shares：installs 有对应行（含 deviceName），未知 id 不出现。
	// bob-dev2 的再登记命中同一台设备（名字只在首登记写入，仍是 bob-dev）。
	_, raw, _ := authedDo(t, tsrv, "GET", env.otherToken, "/api/shares")
	out := decode[struct {
		Installs map[string][]db.InstallStatusRow `json:"installs"`
	}](t, raw)
	rows, ok := out.Installs[teamID]
	if !ok || len(rows) != 1 {
		t.Fatalf("installs[%s] = %v (all: %s)", teamID, rows, raw)
	}
	if rows[0].DeviceName != "bob-dev" || rows[0].State != "ok" || rows[0].Version != 1 ||
		rows[0].DeviceID != bobDev {
		t.Fatalf("install row = %+v", rows[0])
	}
	if _, ok := out.Installs["no-such-share"]; ok {
		t.Error("unknown share id leaked into installs")
	}

	// 设备归属隔离：bob 设备上的安装状态不出现在 alice 的列表里
	_, raw, _ = authedDo(t, tsrv, "GET", env.userToken, "/api/shares")
	out = decode[struct {
		Installs map[string][]db.InstallStatusRow `json:"installs"`
	}](t, raw)
	if len(out.Installs) != 0 {
		t.Errorf("alice sees installs from bob's device: %s", raw)
	}

	// 非法行整批 400：坏 state、version<1、非法 agent、超长 detail
	for i, bad := range [][]share.InstallReport{
		{{ShareID: teamID, Version: 1, State: "hacked", Agents: []string{"claude"}}},
		{{ShareID: teamID, Version: 0, State: "ok", Agents: []string{"claude"}}},
		{{ShareID: teamID, Version: 1, State: "ok", Agents: []string{"cursor"}}},
		{{ShareID: teamID, Version: 1, State: "ok", Agents: []string{"claude"}, Detail: strings.Repeat("x", 2001)}},
	} {
		if code, _ := jsonRequest(t, tsrv, http.MethodPut, "Bearer "+env.otherToken, "/api/device/installs", bad); code != 400 {
			t.Errorf("bad report #%d = %d, want 400", i, code)
		}
	}
	// 被拒的整批上报不得动已入库的状态
	_, raw, _ = authedDo(t, tsrv, "GET", env.otherToken, "/api/shares")
	out = decode[struct {
		Installs map[string][]db.InstallStatusRow `json:"installs"`
	}](t, raw)
	if len(out.Installs[teamID]) != 1 {
		t.Errorf("rejected batch clobbered stored installs: %s", raw)
	}

	// 上报里含不可见分享的行 → 不出现在 GET /api/shares 的 installs（撤回后
	// bob 再也看不到那个键，哪怕库里的安装状态还在）
	if code, _ := jsonRequest(t, tsrv, http.MethodPut, "Bearer "+env.userToken,
		"/api/shares/skill/"+teamID, map[string]any{"shared": false}); code != 200 {
		t.Fatalf("toggle off = %d", code)
	}
	_, raw, _ = authedDo(t, tsrv, "GET", env.otherToken, "/api/shares")
	out = decode[struct {
		Installs map[string][]db.InstallStatusRow `json:"installs"`
	}](t, raw)
	if _, ok := out.Installs[teamID]; ok {
		t.Errorf("revoked share still in installs: %s", raw)
	}
}

// TestShareVersionAndPreview 版本定义与 SKILL.md 预览：定义能解回 MCPSpec 且
// 槽引用完好；预览返回发布的 SKILL.md 正文；坏版本号、不可见分享、坏 kind 拒。
func TestShareVersionAndPreview(t *testing.T) {
	_, tsrv, env := newShareEnv(t)
	teamID, _ := setupInstalledShare(t, tsrv, env)
	mcpID := setupMCPShare(t, tsrv, env)
	privID := setupPrivateShare(t, tsrv, env)

	// MCP 版本定义：Definition 能解码回 MCPSpec 且含槽引用；Secrets 列出槽名
	code, body, _ := authedDo(t, tsrv, "GET", env.otherToken, "/api/shares/mcp/"+mcpID+"/versions/1")
	if code != 200 {
		t.Fatalf("mcp version = %d %s", code, body)
	}
	ver := decode[share.ShareVersion](t, body)
	if ver.Kind != share.KindMCP || ver.Name != "github" || ver.Version != 1 ||
		ver.ContentSHA != mcpGitHubSpec().ContentSHA() || ver.ArchiveSHA != "" {
		t.Fatalf("mcp version = %+v", ver)
	}
	var spec share.MCPSpec
	if err := json.Unmarshal([]byte(ver.Definition), &spec); err != nil {
		t.Fatalf("definition not decodable: %v (%s)", err, ver.Definition)
	}
	if spec.Env["GITHUB_TOKEN"] != "{{lumen-secret:GITHUB_TOKEN}}" {
		t.Fatalf("spec env = %+v, want slot reference", spec.Env)
	}
	if len(ver.Secrets) != 1 || ver.Secrets[0] != "GITHUB_TOKEN" {
		t.Fatalf("secrets = %+v", ver.Secrets)
	}

	// skill 版本 preview：返回 SKILL.md 正文（与发布包内容一致）
	code, body, _ = authedDo(t, tsrv, "GET", env.otherToken, "/api/shares/skill/"+teamID+"/versions/1/preview")
	if code != 200 {
		t.Fatalf("preview = %d %s", code, body)
	}
	prev := decode[struct {
		SkillMd string `json:"skillMd"`
	}](t, body)
	if prev.SkillMd != "hello" {
		t.Fatalf("skillMd = %q, want %q", prev.SkillMd, "hello")
	}

	// 坏版本号 / 坏 kind / 不可见分享 → 404
	for _, path := range []string{
		"/api/shares/skill/" + teamID + "/versions/0",
		"/api/shares/skill/" + teamID + "/versions/0/preview",
		"/api/shares/skill/" + teamID + "/versions/abc",
		"/api/shares/skill/" + privID + "/versions/1", // bob 不可见
		"/api/shares/skill/" + privID + "/versions/1/preview",
		"/api/shares/mcp/" + mcpID + "/versions/1/preview", // preview 仅 skill
		"/api/shares/worm/" + teamID + "/versions/1",       // 坏 kind
	} {
		if code, _, _ = authedDo(t, tsrv, "GET", env.otherToken, path); code != 404 {
			t.Errorf("GET %s = %d, want 404", path, code)
		}
	}
}

// TestWriteDBErrBadRequest 钉住新哨兵的 HTTP 映射：db.ErrBadRequest → 400。
func TestWriteDBErrBadRequest(t *testing.T) {
	rec := httptest.NewRecorder()
	writeDBErr(rec, fmt.Errorf("wrap: %w", db.ErrBadRequest))
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "bad_request") {
		t.Fatalf("writeDBErr(ErrBadRequest) = %d %s, want 400 bad_request", rec.Code, rec.Body.String())
	}
}

// install 指令经 GET /api/device/jobs 下发时必须带 Version（冒烟抓到的缺失
// 通道：S2 的 wire 映射只填 prepare 需要的字段，install 拿到 0 版本必然
// failed 终态"指令缺少版本号"）。设备侧 Bearer 取自己名下的 pending 指令。
func TestDeviceJobsCarryInstallVersion(t *testing.T) {
	_, tsrv, env := newShareEnv(t)
	shareID, _ := setupInstalledShare(t, tsrv, env)
	bobDev := registerDevice(t, tsrv, env.otherToken, "bob-dev2")

	code, body := jsonRequest(t, tsrv, http.MethodPost, "Bearer "+env.otherToken,
		"/api/shares/skill/"+shareID+"/install", map[string]string{"deviceId": bobDev})
	if code != 200 {
		t.Fatalf("install = %d %s", code, body)
	}
	req, _ := http.NewRequest("GET", tsrv.URL+"/api/device/jobs", nil)
	req.Header.Set("Authorization", "Bearer "+env.otherToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var jobs share.JobsResponse
	json.NewDecoder(resp.Body).Decode(&jobs)
	resp.Body.Close()
	for _, j := range jobs.Jobs {
		if j.Kind == "install" && j.ShareID == shareID {
			if j.Version != 1 {
				t.Fatalf("install job version = %d, want 1（job=%+v）", j.Version, j)
			}
			if j.TargetKind != "skill" {
				t.Fatalf("install job targetKind = %q, want skill", j.TargetKind)
			}
			// revoked 接线（冒烟抓到的缺失通道）：bob 上报已装 → alice 关开关
			// → bob 的 jobs 响应应带 revoked=[shareID]
			if code, b := jsonRequest(t, tsrv, http.MethodPut, "Bearer "+env.otherToken,
				"/api/device/installs", []map[string]any{
					{"shareId": shareID, "version": 1, "state": "ok", "agents": []string{"claude"}},
				}); code != 200 {
				t.Fatalf("put installs = %d %s", code, b)
			}
			if code, b := jsonRequest(t, tsrv, http.MethodPut, "Bearer "+env.userToken,
				"/api/shares/skill/"+shareID, map[string]any{"shared": false}); code != 200 {
				t.Fatalf("toggle off = %d %s", code, b)
			}
			req2, _ := http.NewRequest("GET", tsrv.URL+"/api/device/jobs", nil)
			req2.Header.Set("Authorization", "Bearer "+env.otherToken)
			resp2, err := http.DefaultClient.Do(req2)
			if err != nil {
				t.Fatal(err)
			}
			var jobs2 share.JobsResponse
			json.NewDecoder(resp2.Body).Decode(&jobs2)
			resp2.Body.Close()
			found := false
			for _, r := range jobs2.Revoked {
				if r.ShareID == shareID {
					found = true
				}
			}
			if !found {
				t.Fatalf("revoked missing %s: %+v", shareID, jobs2.Revoked)
			}
			return
		}
	}
	t.Fatalf("no install job for %s: %+v", shareID, jobs.Jobs)
}
