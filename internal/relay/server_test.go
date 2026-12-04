package relay

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"logrelay/internal/config"
	"logrelay/internal/proto"
)

const (
	clientToken = "1111111111111111111111111111111111111111111111111111111111111111"
	agentToken  = "2222222222222222222222222222222222222222222222222222222222222222"
)

func testServer(t *testing.T, lease time.Duration) *httptest.Server {
	t.Helper()
	dir := t.TempDir()
	store, err := OpenStore(dir+"/relay.db", lease, 30*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	cfg := Config{DataDir: dir, MaxUploadMB: 1, ClientTokens: []string{clientToken}, AgentTokens: []string{agentToken}, PollWaitMax: config.Duration{Duration: 5 * time.Second}}
	if err := Prepare(cfg); err != nil {
		t.Fatal(err)
	}
	return httptest.NewServer(NewServer(store, cfg).Handler())
}

func request(t *testing.T, client *http.Client, method, url, token string, body io.Reader, contentType string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func create(t *testing.T, server *httptest.Server, nonce, kind string) proto.Task {
	t.Helper()
	data, _ := json.Marshal(proto.CreateTask{Type: kind, ClientNonce: nonce, Params: json.RawMessage(`{"since":"72h"}`)})
	if kind == proto.TypePing {
		data, _ = json.Marshal(proto.CreateTask{Type: kind, ClientNonce: nonce})
	}
	resp := request(t, server.Client(), http.MethodPost, server.URL+"/v1/tasks", clientToken, bytes.NewReader(data), "application/json")
	defer resp.Body.Close()
	var task proto.Task
	if err := json.NewDecoder(resp.Body).Decode(&task); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("create status %d", resp.StatusCode)
	}
	return task
}

func next(t *testing.T, server *httptest.Server) proto.Lease {
	t.Helper()
	resp := request(t, server.Client(), http.MethodGet, server.URL+"/v1/tasks/next?wait=0", agentToken, nil, "")
	defer resp.Body.Close()
	var answer proto.NextTask
	body, _ := io.ReadAll(resp.Body)
	if err := json.Unmarshal(body, &answer); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || answer.Task == nil {
		t.Fatalf("next response: %d %+v %s", resp.StatusCode, answer, body)
	}
	return *answer.Task
}

func result(t *testing.T, server *httptest.Server, lease proto.Lease, content []byte, message string, shaOverride string) *http.Response {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	sha := sha256.Sum256(content)
	shaText := hex.EncodeToString(sha[:])
	if shaOverride != "" {
		shaText = shaOverride
	}
	meta, _ := json.Marshal(proto.ResultMeta{Error: message, SHA256: shaText, FilesCount: 2})
	_ = writer.WriteField("meta", string(meta))
	if len(content) != 0 {
		part, _ := writer.CreateFormFile("file", "logs.zip")
		_, _ = part.Write(content)
	}
	_ = writer.Close()
	req, _ := http.NewRequest(http.MethodPost, server.URL+"/v1/tasks/"+lease.TaskID+"/result", &body)
	req.Header.Set("Authorization", "Bearer "+agentToken)
	req.Header.Set("X-Claim-Token", lease.ClaimToken)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func getTask(t *testing.T, server *httptest.Server, id string) proto.Task {
	t.Helper()
	resp := request(t, server.Client(), http.MethodGet, server.URL+"/v1/tasks/"+id, clientToken, nil, "")
	defer resp.Body.Close()
	var task proto.Task
	_ = json.NewDecoder(resp.Body).Decode(&task)
	return task
}

func TestLifecycleAndIdempotency(t *testing.T) {
	server := testServer(t, time.Minute)
	defer server.Close()
	first, second := create(t, server, "0123456789abcdef", proto.TypeCollect), create(t, server, "0123456789abcdef", proto.TypeCollect)
	if first.ID != second.ID {
		t.Fatal("same nonce created two tasks")
	}
	lease := next(t, server)
	content := []byte("PK sample log archive")
	resp := result(t, server, lease, content, "", "")
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("result: %d %s", resp.StatusCode, body)
	}
	resp.Body.Close()
	task := getTask(t, server, first.ID)
	if task.Status != proto.Done || task.FileSize != int64(len(content)) {
		t.Fatalf("unexpected task: %+v", task)
	}
	resp = result(t, server, lease, content, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retry: %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = request(t, server.Client(), http.MethodGet, server.URL+"/v1/files/"+task.FileID, clientToken, nil, "")
	actual, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !bytes.Equal(actual, content) {
		t.Fatalf("file content changed: status=%d actual=%q expected=%q", resp.StatusCode, actual, content)
	}
}

func TestAuthAndConcurrentClaim(t *testing.T) {
	server := testServer(t, time.Minute)
	defer server.Close()
	resp := request(t, server.Client(), http.MethodGet, server.URL+"/v1/tasks/next?wait=0", clientToken, nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatal("client token claimed task")
	}
	resp.Body.Close()
	task := create(t, server, "fedcba9876543210", proto.TypePing)
	var wg sync.WaitGroup
	statuses := make(chan int, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := request(t, server.Client(), http.MethodGet, server.URL+"/v1/tasks/next?wait=0", agentToken, nil, "")
			r.Body.Close()
			statuses <- r.StatusCode
		}()
	}
	wg.Wait()
	close(statuses)
	ok, busy := 0, 0
	for status := range statuses {
		if status == http.StatusOK {
			ok++
		}
		if status == http.StatusConflict {
			busy++
		}
	}
	if ok != 1 || busy != 1 || getTask(t, server, task.ID).Status != proto.Claimed {
		t.Fatalf("claim results ok=%d busy=%d", ok, busy)
	}
}

func TestExpiredLeaseRejectsResultAndPings(t *testing.T) {
	server := testServer(t, time.Second)
	defer server.Close()
	task := create(t, server, "0123456789abcdee", proto.TypePing)
	lease := next(t, server)
	time.Sleep(2100 * time.Millisecond)
	t.Logf("lease until %s now %s", lease.LeaseUntil, time.Now())
	resp := result(t, server, lease, nil, "", "")
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expired result accepted: %d", resp.StatusCode)
	}
	resp.Body.Close()
	server = testServer(t, time.Minute)
	defer server.Close()
	task = create(t, server, "0123456789abcdff", proto.TypePing)
	lease = next(t, server)
	resp = result(t, server, lease, nil, "", "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || getTask(t, server, task.ID).Status != proto.Done {
		t.Fatal("ping not completed")
	}
}

func TestChecksumAndFailure(t *testing.T) {
	server := testServer(t, time.Minute)
	defer server.Close()
	task := create(t, server, "0123456789abcd00", proto.TypeCollect)
	lease := next(t, server)
	resp := result(t, server, lease, []byte("data"), "", strings.Repeat("0", 64))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatal("invalid checksum accepted")
	}
	resp.Body.Close()
	resp = result(t, server, lease, nil, "file read failed", "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatal("failure rejected")
	}
	if task = getTask(t, server, task.ID); task.Status != proto.Failed || task.Error != "file read failed" {
		t.Fatalf("task failure not recorded: %+v", task)
	}
}
