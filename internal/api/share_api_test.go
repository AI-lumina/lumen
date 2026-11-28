package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lumen/internal/share"
)

// 分享 S2：prepare、草稿上传（含服务端纵深扫描）、发布、列表、开关
// （设计文档 §7.4、§8，计划 2026-11-28 Task 4）。

// shareAPIEnv 是一组登录用户与已登记、已上报清单的设备。
type shareAPIEnv struct {
	userToken  string // alice 的 Bearer（网页与设备端点通用）
	deviceID   string
	otherToken string // bob 的 Bearer（bob 也有自己的已登记设备）
	adminToken string // tester 的 Bearer（首用户自动 admin）
}

// demoFileSHA 是测试 skill 唯一文件 SKILL.md（内容 "hello"）的文件指纹。
var demoFileSHA = shaHexTest("hello")

// demoManifest 是测试 skill 的清单：与 uploadDraft 上传的包逐字节一致。
// content_sha 以清单指纹为准——服务端会校验 manifest.ContentSHA() 与草稿
// （来自清单行）一致，三处（清单上报、上传字段、draft）必须同源。
func demoManifest() share.SkillManifest {
	return share.SkillManifest{
		Name: "demo", Description: "d",
		Files: []share.SkillFile{{Path: "SKILL.md", SHA256: demoFileSHA, Size: 5, Executable: false}},
	}
}

func demoContentSHA() string { return demoManifest().ContentSHA() }

func demoDefinition() string {
	b, _ := json.Marshal(demoManifest())
	return string(b)
}

func newShareEnv(t *testing.T) (*Server, *httptest.Server, *shareAPIEnv) {
	t.Helper()
	s, tsrv := newTestServer(t)
	// 首用户 → admin
	mustCreateUser(t, s, "tester")
	mustCreateUser(t, s, "alice")
	mustCreateUser(t, s, "bob")
	env := &shareAPIEnv{
		adminToken: login(t, tsrv, "tester", testUserPassword),
		userToken:  login(t, tsrv, "alice", testUserPassword),
		otherToken: login(t, tsrv, "bob", testUserPassword),
	}
	// alice 登记设备并上报一条 skill 清单；bob 也登记一台：外来上传被拒
	// 要落在"草稿归属"（403）上，而不是"设备未登记"（404）。
	env.deviceID = registerDevice(t, tsrv, env.userToken, "dev1")
	registerDevice(t, tsrv, env.otherToken, "bob-dev")

	rep := share.CatalogReport{
		Skills: []share.CatalogItem{{
			Key: "C:\\u\\skills\\demo", Name: "demo", ContentSHA: demoContentSHA(),
			Agents: []string{"claude"}, Description: "d", Size: 5, FileCount: 1,
		}},
		MCPs: []share.CatalogItem{},
	}
	if err := putCatalogBody(t, tsrv.URL, env.userToken, rep); err != nil {
		t.Fatal(err)
	}
	return s, tsrv, env
}

func shaHexTest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// putCatalogBody 直接构造 catalog 上传（PUT /api/device/catalog，Bearer）。
func putCatalogBody(t *testing.T, tsURL, token string, rep share.CatalogReport) error {
	t.Helper()
	body, _ := json.Marshal(rep)
	req, _ := http.NewRequest("PUT", tsURL+"/api/device/catalog", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("catalog %d: %s", resp.StatusCode, b)
	}
	return nil
}

func prepareShare(t *testing.T, tsrv *httptest.Server, token, deviceID, itemKey string) (jobID, draftID string) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{
		"kind": share.KindSkill, "deviceId": deviceID, "itemKey": itemKey,
	})
	req, _ := http.NewRequest("POST", tsrv.URL+"/api/shares/prepare", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		JobID   string `json:"jobId"`
		DraftID string `json:"draftId"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("prepare %d", resp.StatusCode)
	}
	return out.JobID, out.DraftID
}

// uploadDraft 构造 skill 草稿的 multipart 并上传（清单与包为 demo 那套）。
func uploadDraft(t *testing.T, tsrv *httptest.Server, token, draftID, archiveSha string, archive []byte) (int, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fields := map[string]string{
		"kind":       share.KindSkill,
		"name":       "demo",
		"contentSha": demoContentSHA(),
		"definition": demoDefinition(),
		"secrets":    `[]`,
		"size":       "5",
		"fileCount":  "1",
		"archiveSha": archiveSha,
	}
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	fw, err := mw.CreateFormFile("archive", "archive.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(archive); err != nil {
		t.Fatal(err)
	}
	mw.Close()
	return uploadDraftRaw(t, tsrv, token, draftID, &buf, mw.FormDataContentType())
}

// uploadDraftRaw 直接上传一个已构造好的 multipart 体（拒绝路径用）。
func uploadDraftRaw(t *testing.T, tsrv *httptest.Server, token, draftID string, body *bytes.Buffer, ctype string) (int, string) {
	t.Helper()
	req, err := http.NewRequest("POST", tsrv.URL+"/api/shares/drafts/"+draftID, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", ctype)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp.StatusCode, string(b)
}

func TestPrepareAndDraftLifecycle(t *testing.T) {
	s, tsrv, env := newShareEnv(t)
	_ = s
	hello := []byte("hello")
	arch, err := share.BuildArchive(map[string][]byte{"SKILL.md": hello}, nil)
	if err != nil {
		t.Fatal(err)
	}
	archSha := shaHexTest(string(arch))

	jobID, draftID := prepareShare(t, tsrv, env.userToken, env.deviceID, "C:\\u\\skills\\demo")
	if jobID == "" || draftID == "" {
		t.Fatal("empty ids")
	}

	// bob 的 token 不行——草稿属于 alice 的设备（bob 已登记自己的设备，
	// 被拒落在草稿归属上）
	if st, body := uploadDraft(t, tsrv, env.otherToken, draftID, archSha, arch); st != 403 {
		t.Fatalf("foreign upload = %d %s, want 403", st, body)
	}
	if st, _ := uploadDraft(t, tsrv, env.userToken, draftID, archSha, arch); st != 200 {
		t.Fatalf("upload failed")
	}

	// 发布 → 版本 1；共享列表带 @发布者用户名
	pub, _ := json.Marshal(map[string]string{"visibility": "team"})
	req, _ := http.NewRequest("POST", tsrv.URL+"/api/shares/drafts/"+draftID+"/publish", bytes.NewReader(pub))
	req.Header.Set("Authorization", "Bearer "+env.userToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("publish = %d", resp.StatusCode)
	}

	st, body, _ := authedDo(t, tsrv, "GET", env.otherToken, "/api/shares?kind=skill")
	if st != 200 || !strings.Contains(string(body), `"ownerUsername":"alice"`) {
		t.Fatalf("list = %d %s", st, body)
	}

	// 内容没变再发布 → 409 content_unchanged
	_, draftID2 := prepareShare(t, tsrv, env.userToken, env.deviceID, "C:\\u\\skills\\demo")
	if st, _ := uploadDraft(t, tsrv, env.userToken, draftID2, archSha, arch); st != 200 {
		t.Fatalf("re-upload failed")
	}
	req2, _ := http.NewRequest("POST", tsrv.URL+"/api/shares/drafts/"+draftID2+"/publish", bytes.NewReader(pub))
	req2.Header.Set("Authorization", "Bearer "+env.userToken)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	b2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != 409 || !strings.Contains(string(b2), "content_unchanged") {
		t.Fatalf("unchanged publish = %d %s", resp2.StatusCode, b2)
	}
}

func TestDraftUploadServerSideScan(t *testing.T) {
	_, tsrv, env := newShareEnv(t)
	// 打包含密钥的文件：客户端被绕过时，服务端扫描兜底。清单与包必须一致
	// （否则服务端在指纹比对处就拒了，根本扫不到内容），所以先把这份坏内容
	// 的清单指纹上报成设备清单，prepare 出的草稿才认这份内容。
	bad := []byte("token = \"sk-ant-abcdefghijklmnopqrst\"\n")
	arch, err := share.BuildArchive(map[string][]byte{"SKILL.md": bad}, nil)
	if err != nil {
		t.Fatal(err)
	}
	badManifest := share.SkillManifest{
		Name: "demo",
		Files: []share.SkillFile{{
			Path: "SKILL.md", SHA256: shaHexTest(string(bad)), Size: int64(len(bad)), Executable: false,
		}},
	}
	def, _ := json.Marshal(badManifest)
	rep := share.CatalogReport{
		Skills: []share.CatalogItem{{
			Key: "C:\\u\\skills\\demo", Name: "demo", ContentSHA: badManifest.ContentSHA(),
			Agents: []string{"claude"},
		}},
		MCPs: []share.CatalogItem{},
	}
	if err := putCatalogBody(t, tsrv.URL, env.userToken, rep); err != nil {
		t.Fatal(err)
	}
	_, draftID := prepareShare(t, tsrv, env.userToken, env.deviceID, "C:\\u\\skills\\demo")

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fields := map[string]string{
		"kind":       share.KindSkill,
		"name":       "demo",
		"contentSha": badManifest.ContentSHA(),
		"definition": string(def),
		"secrets":    `[]`,
		"size":       fmt.Sprint(len(bad)),
		"fileCount":  "1",
		"archiveSha": shaHexTest(string(arch)),
	}
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	fw, _ := mw.CreateFormFile("archive", "archive.tar.gz")
	fw.Write(arch)
	mw.Close()
	st, body := uploadDraftRaw(t, tsrv, env.userToken, draftID, &buf, mw.FormDataContentType())
	if st != 400 || !strings.Contains(body, "blocked_by_redact") {
		t.Fatalf("server scan = %d %s, want 400 blocked_by_redact", st, body)
	}
}

func TestTogglePermissions(t *testing.T) {
	s, tsrv, env := newShareEnv(t)
	_ = s
	hello := []byte("hello")
	arch, _ := share.BuildArchive(map[string][]byte{"SKILL.md": hello}, nil)
	archSha := shaHexTest(string(arch))
	_, draftID := prepareShare(t, tsrv, env.userToken, env.deviceID, "C:\\u\\skills\\demo")
	uploadDraft(t, tsrv, env.userToken, draftID, archSha, arch)
	pub, _ := json.Marshal(map[string]string{"visibility": "team"})
	req, _ := http.NewRequest("POST", tsrv.URL+"/api/shares/drafts/"+draftID+"/publish", bytes.NewReader(pub))
	req.Header.Set("Authorization", "Bearer "+env.userToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	// 拿 share id
	_, body, _ := authedDo(t, tsrv, "GET", env.userToken, "/api/shares?kind=skill")
	var list struct {
		Shares []struct {
			ID     string `json:"id"`
			Shared bool   `json:"shared"`
		} `json:"shares"`
	}
	json.Unmarshal(body, &list)
	if len(list.Shares) != 1 {
		t.Fatalf("list = %s", body)
	}
	id := list.Shares[0].ID

	// bob 不能开关 alice 的 team 分享
	tog, _ := json.Marshal(map[string]any{"shared": false})
	reqB, _ := http.NewRequest("PUT", tsrv.URL+"/api/shares/skill/"+id, bytes.NewReader(tog))
	reqB.Header.Set("Authorization", "Bearer "+env.otherToken)
	respB, err := http.DefaultClient.Do(reqB)
	if err != nil {
		t.Fatal(err)
	}
	respB.Body.Close()
	if respB.StatusCode != 403 {
		t.Fatalf("bob toggle = %d, want 403", respB.StatusCode)
	}
	// alice 自己可以
	reqA, _ := http.NewRequest("PUT", tsrv.URL+"/api/shares/skill/"+id, bytes.NewReader(tog))
	reqA.Header.Set("Authorization", "Bearer "+env.userToken)
	respA, err := http.DefaultClient.Do(reqA)
	if err != nil {
		t.Fatal(err)
	}
	respA.Body.Close()
	if respA.StatusCode != 200 {
		t.Fatalf("owner toggle = %d", respA.StatusCode)
	}
	// bob 现在看不到了（shared=0）
	_, body2, _ := authedDo(t, tsrv, "GET", env.otherToken, "/api/shares?kind=skill")
	if strings.Contains(string(body2), id) {
		t.Fatalf("bob still sees toggled-off share: %s", body2)
	}
}

// TestValidCatalogRow 是 E12 行校验的单元测试（设计增补 §4）。现行 wire 形态下
// meta 由服务端对整条目 marshal 生成、经 HTTP 恒合法，行级拒绝只能在包内直测。
func TestValidCatalogRow(t *testing.T) {
	if !validCatalogRow("n", `{"description":"d"}`) {
		t.Fatal("valid row rejected")
	}
	for _, bad := range []struct{ name, meta string }{
		{"", `{"a":1}`},  // 空 name
		{"n", `{broken`}, // 非法 JSON
		{"n", `[]`},      // 非对象
		{"n", `{}`},      // 空对象
	} {
		if validCatalogRow(bad.name, bad.meta) {
			t.Fatalf("bad row accepted: %q %q", bad.name, bad.meta)
		}
	}
}

func TestDeviceCatalogE12Validation(t *testing.T) {
	_, tsrv, env := newShareEnv(t)
	// 只测解码拒绝路径：条目对象里塞一个畸形 meta 键，请求体整体畸形 →
	// 400 整批拒绝。行级校验（validCatalogRow）在现行 wire 下经 HTTP 不可能
	// 返回 false，由 TestValidCatalogRow 单元测试覆盖。
	rep := share.CatalogReport{
		Skills: []share.CatalogItem{{
			Key: "k", Name: "n", ContentSHA: "s", Agents: []string{"claude"},
		}},
		MCPs: []share.CatalogItem{},
	}
	body, _ := json.Marshal(rep)
	body = []byte(strings.Replace(string(body),
		`"agents":["claude"]`, `"agents":["claude"],"meta":{broken`, 1))
	req, _ := http.NewRequest("PUT", tsrv.URL+"/api/device/catalog", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+env.userToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("broken meta = %d, want 400", resp.StatusCode)
	}
}

// TestSkillDraftSecretsPinnedEmpty 钉住 skill 的 secrets 元数据恒为空（§7.3）：
// 设备被绕过时也不能把密钥值借 secrets 字段夹带进 share_versions.secrets
// （否则 handleShareDetail 会回显给每个查看者）。
func TestSkillDraftSecretsPinnedEmpty(t *testing.T) {
	_, tsrv, env := newShareEnv(t)
	arch, err := share.BuildArchive(map[string][]byte{"SKILL.md": []byte("hello")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, draftID := prepareShare(t, tsrv, env.userToken, env.deviceID, "C:\\u\\skills\\demo")

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fields := map[string]string{
		"kind":       share.KindSkill,
		"name":       "demo",
		"contentSha": demoContentSHA(),
		"definition": demoDefinition(),
		"secrets":    `["TOKEN"]`, // 非空：服务端必须拒绝
		"archiveSha": shaHexTest(string(arch)),
	}
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	fw, _ := mw.CreateFormFile("archive", "archive.tar.gz")
	fw.Write(arch)
	mw.Close()
	st, body := uploadDraftRaw(t, tsrv, env.userToken, draftID, &buf, mw.FormDataContentType())
	if st != 400 || !strings.Contains(body, "secrets_mismatch") {
		t.Fatalf("secrets bypass = %d %s, want 400 secrets_mismatch", st, body)
	}
}

// 设备能取到 prepare 指令并回报结果；重复回报无副作用。
func TestDeviceJobDistribution(t *testing.T) {
	_, tsrv, env := newShareEnv(t)
	jobID, _ := prepareShare(t, tsrv, env.userToken, env.deviceID, "C:\\u\\skills\\demo")

	// 设备取指令
	req, _ := http.NewRequest("GET", tsrv.URL+"/api/device/jobs", nil)
	req.Header.Set("Authorization", "Bearer "+env.userToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var jobs share.JobsResponse
	json.NewDecoder(resp.Body).Decode(&jobs)
	resp.Body.Close()
	if len(jobs.Jobs) != 1 || jobs.Jobs[0].ID != jobID || jobs.Jobs[0].Kind != "prepare" {
		t.Fatalf("jobs = %+v", jobs.Jobs)
	}
	// item_key 经 LEFT JOIN 从草稿带出（Task 6）：prepare 客户端靠它定位文件
	if jobs.Jobs[0].ItemKey != "C:\\u\\skills\\demo" {
		t.Fatalf("job itemKey = %q", jobs.Jobs[0].ItemKey)
	}

	// 回报结果
	res, _ := json.Marshal(share.JobResult{Status: "ok", Detail: "claude"})
	req2, _ := http.NewRequest("POST", tsrv.URL+"/api/device/jobs/"+jobID+"/result", bytes.NewReader(res))
	req2.Header.Set("Authorization", "Bearer "+env.userToken)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != 200 {
		t.Fatalf("result = %d", resp2.StatusCode)
	}
	// 再取：已完成的指令不再出现
	req3, _ := http.NewRequest("GET", tsrv.URL+"/api/device/jobs", nil)
	req3.Header.Set("Authorization", "Bearer "+env.userToken)
	resp3, err := http.DefaultClient.Do(req3)
	if err != nil {
		t.Fatal(err)
	}
	var jobs2 share.JobsResponse
	json.NewDecoder(resp3.Body).Decode(&jobs2)
	resp3.Body.Close()
	if len(jobs2.Jobs) != 0 {
		t.Fatalf("done job still listed: %+v", jobs2.Jobs)
	}

	// 幂等：重复回报无副作用（state='pending' 才更新）
	res4, _ := json.Marshal(share.JobResult{Status: "failed", Detail: "x"})
	req4, _ := http.NewRequest("POST", tsrv.URL+"/api/device/jobs/"+jobID+"/result", bytes.NewReader(res4))
	req4.Header.Set("Authorization", "Bearer "+env.userToken)
	resp4, err := http.DefaultClient.Do(req4)
	if err != nil {
		t.Fatal(err)
	}
	resp4.Body.Close()
	if resp4.StatusCode != 200 {
		t.Fatalf("duplicate result = %d", resp4.StatusCode)
	}

	// 跨设备：bob 的 token 不能回报 alice 的指令（别人的指令 404，不泄露存在性）
	if _, draftID3 := prepareShare(t, tsrv, env.userToken, env.deviceID, "C:\\u\\skills\\demo"); draftID3 == "" {
		t.Fatal("re-prepare failed")
	}
	req5, _ := http.NewRequest("GET", tsrv.URL+"/api/device/jobs", nil)
	req5.Header.Set("Authorization", "Bearer "+env.userToken)
	resp5, err := http.DefaultClient.Do(req5)
	if err != nil {
		t.Fatal(err)
	}
	var jobs3 share.JobsResponse
	json.NewDecoder(resp5.Body).Decode(&jobs3)
	resp5.Body.Close()
	if len(jobs3.Jobs) == 0 {
		t.Fatal("no pending job to probe with")
	}
	req6, _ := http.NewRequest("POST", tsrv.URL+"/api/device/jobs/"+jobs3.Jobs[0].ID+"/result", bytes.NewReader(res))
	req6.Header.Set("Authorization", "Bearer "+env.otherToken)
	resp6, err := http.DefaultClient.Do(req6)
	if err != nil {
		t.Fatal(err)
	}
	resp6.Body.Close()
	if resp6.StatusCode != 404 {
		t.Fatalf("cross-device result = %d, want 404", resp6.StatusCode)
	}

	// 白名单：非法 status → 400，且指令不被消耗
	res7, _ := json.Marshal(share.JobResult{Status: "hacked", Detail: ""})
	req7, _ := http.NewRequest("POST", tsrv.URL+"/api/device/jobs/"+jobs3.Jobs[0].ID+"/result", bytes.NewReader(res7))
	req7.Header.Set("Authorization", "Bearer "+env.userToken)
	resp7, err := http.DefaultClient.Do(req7)
	if err != nil {
		t.Fatal(err)
	}
	resp7.Body.Close()
	if resp7.StatusCode != 400 {
		t.Fatalf("bogus status = %d, want 400", resp7.StatusCode)
	}
}
