package relay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"testing"
	"time"

	"logrelay/internal/config"
	"logrelay/internal/proto"
)

func newSaaSTestServer(t *testing.T, billingEnabled bool) (*httptest.Server, *Store) {
	t.Helper()
	dir := t.TempDir()
	store, err := OpenStore(dir+"/saas.db", time.Minute, 30*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	allow := true
	cfg := Config{
		DataDir:           dir,
		AdminToken:        "super-admin-secret",
		AllowRegistration: &allow,
		Billing:           BillingConfig{Enabled: billingEnabled, MaxDownloadsPerFile: 20},
		MaxUploadMB:       10,
		PollWaitMax:       config.Duration{Duration: time.Second},
		Retention:         Retention{FilesDays: 7, TasksDays: 14},
	}
	if err := Prepare(cfg); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(NewServer(store, cfg).Handler())
	t.Cleanup(srv.Close)
	return srv, store
}

func registerUserClient(t *testing.T, srv *httptest.Server, email string) (*http.Client, User) {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	body, _ := json.Marshal(map[string]string{"email": email, "password": "password123"})
	resp, err := client.Post(srv.URL+"/api/auth/register", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("register %s: %d %s", email, resp.StatusCode, b)
	}
	var u User
	_ = json.NewDecoder(resp.Body).Decode(&u)
	return client, u
}

func mustCreateAgent(t *testing.T, client *http.Client, srv *httptest.Server, name string) (AgentInfo, string, int) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"name": name})
	resp, err := client.Post(srv.URL+"/api/agents", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Agent AgentInfo `json:"agent"`
		Token string    `json:"token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out.Agent, out.Token, resp.StatusCode
}

func mustCreateClientToken(t *testing.T, client *http.Client, srv *httptest.Server, name string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"name": name})
	resp, err := client.Post(srv.URL+"/api/tokens", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create token status %d", resp.StatusCode)
	}
	var out struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out.Token
}

func uploadResultWithToken(t *testing.T, srv *httptest.Server, agentTok string, lease proto.Lease, content []byte) *http.Response {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	sha := sha256.Sum256(content)
	meta, _ := json.Marshal(proto.ResultMeta{SHA256: hex.EncodeToString(sha[:]), FilesCount: 1})
	_ = writer.WriteField("meta", string(meta))
	part, _ := writer.CreateFormFile("file", "logs.zip")
	_, _ = part.Write(content)
	_ = writer.Close()

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/tasks/"+lease.TaskID+"/result", &body)
	req.Header.Set("Authorization", "Bearer "+agentTok)
	req.Header.Set("X-Claim-Token", lease.ClaimToken)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestMultiTenantIsolationAndTargetedDispatch(t *testing.T) {
	srv, _ := newSaaSTestServer(t, false)
	cA, uA := registerUserClient(t, srv, "alice@example.com")
	cB, uB := registerUserClient(t, srv, "bob@example.com")
	if !uA.IsAdmin || uB.IsAdmin {
		t.Fatalf("expected first user admin=true, second admin=false; got %v, %v", uA.IsAdmin, uB.IsAdmin)
	}

	// Self-host mode allows >2 agents
	a1, tokA1, s1 := mustCreateAgent(t, cA, srv, "win-1")
	a2, tokA2, s2 := mustCreateAgent(t, cA, srv, "win-2")
	_, _, s3 := mustCreateAgent(t, cA, srv, "win-3")
	if s1 != http.StatusCreated || s2 != http.StatusCreated || s3 != http.StatusCreated {
		t.Fatalf("self-host should allow >2 agents: %d %d %d", s1, s2, s3)
	}
	_, tokB1, _ := mustCreateAgent(t, cB, srv, "bob-1")
	cliA := mustCreateClientToken(t, cA, srv, "alice-cli")

	// Targeted dispatch to a2
	payload, _ := json.Marshal(proto.CreateTask{
		Type:          proto.TypeCollect,
		TargetAgentID: a2.ID,
		ClientNonce:   "nonce-target-dispatch-001",
		Params:        json.RawMessage(`{"since":"24h"}`),
	})
	resp := request(t, srv.Client(), http.MethodPost, srv.URL+"/v1/tasks", cliA, bytes.NewReader(payload), "application/json")
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("create task: %d", resp.StatusCode)
	}
	var task proto.Task
	_ = json.NewDecoder(resp.Body).Decode(&task)
	resp.Body.Close()

	// Tenant B agent must NOT claim Tenant A's task
	rB := request(t, srv.Client(), http.MethodGet, srv.URL+"/v1/tasks/next?wait=0", tokB1, nil, "")
	var nextB proto.NextTask
	_ = json.NewDecoder(rB.Body).Decode(&nextB)
	rB.Body.Close()
	if nextB.Task != nil {
		t.Fatalf("cross-tenant claim leaked task")
	}

	// Same-tenant agent a1 must NOT claim task targeted at a2
	rA1 := request(t, srv.Client(), http.MethodGet, srv.URL+"/v1/tasks/next?wait=0", tokA1, nil, "")
	var nextA1 proto.NextTask
	_ = json.NewDecoder(rA1.Body).Decode(&nextA1)
	rA1.Body.Close()
	if nextA1.Task != nil {
		t.Fatalf("agent a1 claimed task targeted at a2")
	}

	// Target agent a2 claims and completes it
	rA2 := request(t, srv.Client(), http.MethodGet, srv.URL+"/v1/tasks/next?wait=0", tokA2, nil, "")
	var nextA2 proto.NextTask
	_ = json.NewDecoder(rA2.Body).Decode(&nextA2)
	rA2.Body.Close()
	if nextA2.Task == nil || nextA2.Task.TaskID != task.ID {
		t.Fatalf("agent a2 failed to claim targeted task")
	}
	up := uploadResultWithToken(t, srv, tokA2, *nextA2.Task, []byte("hello-zip"))
	up.Body.Close()
	if up.StatusCode != http.StatusOK {
		t.Fatalf("upload status %d", up.StatusCode)
	}

	// Bob's client token cannot read Alice's task
	cliB := mustCreateClientToken(t, cB, srv, "bob-cli")
	cross := request(t, srv.Client(), http.MethodGet, srv.URL+"/v1/tasks/"+task.ID, cliB, nil, "")
	cross.Body.Close()
	if cross.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-tenant getTask, got %d", cross.StatusCode)
	}
	_ = a1
}

func TestSaaSBillingLimitsAndRedemption(t *testing.T) {
	srv, store := newSaaSTestServer(t, true)
	cA, uA := registerUserClient(t, srv, "saas@example.com")

	// Free plan max_agents = 2
	_, tokA1, s1 := mustCreateAgent(t, cA, srv, "srv-1")
	_, _, s2 := mustCreateAgent(t, cA, srv, "srv-2")
	_, _, s3 := mustCreateAgent(t, cA, srv, "srv-3")
	if s1 != http.StatusCreated || s2 != http.StatusCreated || s3 != http.StatusPaymentRequired {
		t.Fatalf("expected 3rd agent to be blocked with 402, got %d %d %d", s1, s2, s3)
	}

	// Exhaust monthly quota for Free plan (1 GiB) directly in usage_monthly
	ctx := context.Background()
	month := currentMonth(time.Now())
	if _, err := store.db.ExecContext(ctx, `INSERT INTO usage_monthly(tenant_id,month,used_bytes,tasks_count) VALUES(?,?,?,1)`,
		uA.TenantID, month, int64(1024*1024*1024)); err != nil {
		t.Fatal(err)
	}

	cliA := mustCreateClientToken(t, cA, srv, "cli")
	payload, _ := json.Marshal(proto.CreateTask{Type: proto.TypeCollect, ClientNonce: "nonce-quota-block-001"})
	resp := request(t, srv.Client(), http.MethodPost, srv.URL+"/v1/tasks", cliA, bytes.NewReader(payload), "application/json")
	resp.Body.Close()
	if resp.StatusCode != http.StatusPaymentRequired {
		t.Fatalf("expected 402 when quota exhausted, got %d", resp.StatusCode)
	}

	// Admin creates a 1 GB traffic pack code and user redeems it
	codes, err := store.AdminCreateCodes(ctx, "traffic", "", 0, 1, 1)
	if err != nil || len(codes) != 1 {
		t.Fatalf("create traffic code: %v", err)
	}
	redeemBody, _ := json.Marshal(map[string]string{"code": codes[0].Code})
	rResp, err := cA.Post(srv.URL+"/api/billing/redeem", "application/json", bytes.NewReader(redeemBody))
	if err != nil {
		t.Fatal(err)
	}
	rResp.Body.Close()
	if rResp.StatusCode != http.StatusOK {
		t.Fatalf("redeem status %d", rResp.StatusCode)
	}

	// Now creating a task succeeds and uploading deducts from bonus_bytes
	payload2, _ := json.Marshal(proto.CreateTask{Type: proto.TypeCollect, ClientNonce: "nonce-quota-ok-0002"})
	resp2 := request(t, srv.Client(), http.MethodPost, srv.URL+"/v1/tasks", cliA, bytes.NewReader(payload2), "application/json")
	if resp2.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 after traffic pack, got %d", resp2.StatusCode)
	}
	resp2.Body.Close()

	rNext := request(t, srv.Client(), http.MethodGet, srv.URL+"/v1/tasks/next?wait=0", tokA1, nil, "")
	var next proto.NextTask
	_ = json.NewDecoder(rNext.Body).Decode(&next)
	rNext.Body.Close()
	up := uploadResultWithToken(t, srv, tokA1, *next.Task, []byte("1234567890"))
	up.Body.Close()
	if up.StatusCode != http.StatusOK {
		t.Fatalf("upload failed: %d", up.StatusCode)
	}

	ov, err := store.GetTenantBilling(ctx, uA.TenantID)
	if err != nil {
		t.Fatal(err)
	}
	if ov.BonusBytes != int64(1024*1024*1024)-10 {
		t.Fatalf("expected bonus_bytes deducted by 10, got %d", ov.BonusBytes)
	}
	if len(ov.RecentLedger) == 0 || ov.RecentLedger[0].Source != "bonus" {
		t.Fatalf("expected bonus ledger entry, got %+v", ov.RecentLedger)
	}

	// Upgrade to Pro via redemption code -> 3rd agent should now succeed
	proCodes, err := store.AdminCreateCodes(ctx, "plan", "pro", 30, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	proBody, _ := json.Marshal(map[string]string{"code": proCodes[0].Code})
	pResp, _ := cA.Post(srv.URL+"/api/billing/redeem", "application/json", bytes.NewReader(proBody))
	pResp.Body.Close()
	if pResp.StatusCode != http.StatusOK {
		t.Fatalf("redeem pro status %d", pResp.StatusCode)
	}
	_, _, s3After := mustCreateAgent(t, cA, srv, "srv-3")
	if s3After != http.StatusCreated {
		t.Fatalf("expected 3rd agent to succeed on Pro plan, got %d", s3After)
	}
}
