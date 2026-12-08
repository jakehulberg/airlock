package web

// This opt-in harness uses an isolated PostgreSQL schema and fake Kubernetes.
// It is compiled only into the test binary, never either production executable.
import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jakehulberg/airlock/internal/operations"
	"github.com/jakehulberg/airlock/internal/orchestrator"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	dynfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func previewHandler(t *testing.T) http.Handler {
	t.Helper()
	if os.Getenv("AIRLOCK_TEST_DATABASE_URL") == "" {
		t.Skip("requires AIRLOCK_TEST_DATABASE_URL")
	}
	ctx := context.Background()
	dsn := os.Getenv("AIRLOCK_TEST_DATABASE_URL")
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	schemaName := "visual_" + strings.ReplaceAll(operations.ID(), "-", "")
	if _, err = db.Exec(ctx, `CREATE SCHEMA `+schemaName); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Exec(ctx, `DROP SCHEMA `+schemaName+` CASCADE`); db.Close() })
	u, _ := url.Parse(dsn)
	q := u.Query()
	q.Set("search_path", schemaName)
	u.RawQuery = q.Encode()
	store, err := operations.Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.DB.Close)
	if os.Getenv("AIRLOCK_PREVIEW_FOLLOWUPS") == "1" {
		seedFollowUpPreview(t, store)
	}
	pool := &unstructured.Unstructured{Object: map[string]any{"apiVersion": orchestrator.PoolGVR.GroupVersion().String(), "kind": "SandboxWarmPool", "metadata": map[string]any{"name": "claude", "namespace": "agents"}, "spec": map[string]any{"sandboxTemplateRef": map[string]any{"name": "claude"}}}}
	dyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{orchestrator.PoolGVR: "SandboxWarmPoolList", orchestrator.ClaimGVR: "SandboxClaimList"}, pool)
	sb := &orchestrator.Sandboxes{Dynamic: dyn, Kube: kubefake.NewClientset(), Namespace: "agents", DefaultTTL: time.Hour, MaxTTL: 8 * time.Hour}
	if os.Getenv("AIRLOCK_VISUAL_TEST") == "1" {
		dyn.PrependReactor("create", "sandboxclaims", func(action ktesting.Action) (bool, runtime.Object, error) {
			u := action.(ktesting.CreateAction).GetObject().(*unstructured.Unstructured)
			if u.GetName() == "" {
				u.SetName("preview-" + operations.ID()[:8])
			}
			u.SetCreationTimestamp(metav1.Now())
			u.SetUID(types.UID(operations.ID()))
			u.Object["status"] = map[string]any{"sandbox": map[string]any{"name": u.GetName()}, "conditions": []any{map[string]any{"type": "Ready", "status": "True"}}}
			sandbox := &unstructured.Unstructured{Object: map[string]any{"apiVersion": orchestrator.SandboxGVR.GroupVersion().String(), "kind": "Sandbox", "metadata": map[string]any{"name": u.GetName(), "namespace": "agents"}}}
			if err := dyn.Tracker().Create(orchestrator.SandboxGVR, sandbox, "agents"); err != nil {
				return true, nil, err
			}
			_, err := sb.Kube.CoreV1().Pods("agents").Create(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: u.GetName(), Namespace: "agents", UID: types.UID(operations.ID())}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "agent"}}}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}, metav1.CreateOptions{})
			return err != nil, nil, err
		})
	}
	log := slog.New(slog.DiscardHandler)
	tasks := &orchestrator.Tasks{Store: store, Sandboxes: sb, Executor: previewExecutor{}, Container: "agent", Command: []string{"preview"}, Timeout: time.Minute, MaxOutput: 1 << 20, MaxTasks: 100}
	if os.Getenv("AIRLOCK_VISUAL_TEST") == "1" && os.Getenv("AIRLOCK_PREVIEW_FOLLOWUPS") == "1" {
		dyn.PrependReactor("delete", "sandboxclaims", func(action ktesting.Action) (bool, runtime.Object, error) {
			name := action.(ktesting.DeleteAction).GetName()
			_ = sb.Kube.CoreV1().Pods("agents").Delete(ctx, name, metav1.DeleteOptions{})
			_ = dyn.Tracker().Delete(orchestrator.SandboxGVR, "agents", name)
			return false, nil, nil
		})
		workerCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			(&orchestrator.Automation{Store: store, Tasks: tasks, Log: log, Capacity: 4}).Run(workerCtx)
		}()
		t.Cleanup(func() { cancel(); <-done })
	}
	orch := httptest.NewServer((&orchestrator.Server{Store: store, Sandboxes: sb, Tasks: tasks, Token: "preview-only", Log: log}).Handler())
	t.Cleanup(orch.Close)
	cookies, _ := NewCookies(testKey, false)
	h, err := (&Server{Auth: &Auth{cookies: cookies, sessionTTL: time.Hour}, Orchestrator: &Client{BaseURL: orch.URL, Token: "preview-only", HTTP: orch.Client()}, PublicOrigin: previewOrigin(), DefaultTTL: time.Hour, Log: log}).Handler()
	if err != nil {
		t.Fatal(err)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The opt-in preview is accessible both through its configured private URL and loopback.
		// Production always uses Server.sameOrigin without this test-only adjustment.
		if os.Getenv("AIRLOCK_VISUAL_TEST") == "1" && r.Header.Get("Origin") == "http://127.0.0.1:18080" {
			r = r.Clone(r.Context())
			r.Header.Set("Origin", previewOrigin())
		}
		signed := httptest.NewRecorder()
		_ = setCookie(cookies, signed, sessionCookie, User{Subject: "preview-user", Name: "Browser verification"}, time.Hour)
		r.AddCookie(signed.Result().Cookies()[0])
		h.ServeHTTP(w, r)
	})
}
func TestBrowserPreview(t *testing.T) {
	if os.Getenv("AIRLOCK_VISUAL_TEST") != "1" {
		t.Skip("opt-in browser verification harness")
	}
	h := previewHandler(t)
	// Optional live assets for visual iteration; this exists only in the opt-in test binary.
	if dir := os.Getenv("AIRLOCK_PREVIEW_ASSET_DIR"); dir != "" {
		mux := http.NewServeMux()
		mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.Dir(dir))))
		mux.Handle("/", h)
		h = mux
	}
	listener, err := net.Listen("tcp", "127.0.0.1:18080")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: h}
	defer server.Close()
	go server.Serve(listener)
	t.Log("Browser preview on 127.0.0.1:18080; isolated test data, sample executor only")
	<-time.After(60 * time.Minute)
}

func TestOperationsHTTPJourneys(t *testing.T) {
	server := httptest.NewServer(previewHandler(t))
	defer server.Close()
	request := func(method, path string, body any) map[string]any {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, server.URL+"/operations/api"+path, rd)
		req.Header.Set("Content-Type", "application/json")
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, b)
		}
		var v map[string]any
		if err = json.Unmarshal(b, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	agent := request("POST", "/agents", map[string]any{"name": "Research", "pool": "claude", "enabled": true})
	task := request("POST", "/tasks", map[string]any{"title": "Review", "prompt": "Research advisories", "agentId": agent["id"], "approvalRequired": true})
	taskID := task["id"].(string)
	detail := request("GET", "/tasks/"+taskID, nil)
	if detail["task"].(map[string]any)["state"] != "awaiting_approval" {
		t.Fatal(detail)
	}
	request("POST", "/tasks/"+taskID+"/approve", map[string]any{})
	detail = request("GET", "/tasks/"+taskID, nil)
	if detail["task"].(map[string]any)["state"] != "queued" {
		t.Fatal(detail)
	}
	request("POST", "/tasks/"+taskID+"/cancel", map[string]any{})
	detail = request("GET", "/tasks/"+taskID, nil)
	if detail["task"].(map[string]any)["state"] != "cancelled" {
		t.Fatal(detail)
	}
	workflow := request("POST", "/workflows", map[string]any{"name": "Daily research", "steps": []map[string]any{{"key": "research", "agentId": agent["id"], "prompt": "Research", "needs": []string{}}}})
	schedule := request("POST", "/schedules", map[string]any{"name": "Morning research", "workflowId": workflow["id"], "cron": "0 8 * * *", "timezone": "America/Chicago", "concurrency": "forbid", "missed": "once", "enabled": true})
	request("POST", "/schedules/"+schedule["id"].(string)+"/enabled", map[string]any{"enabled": false})
	run := request("POST", "/workflows/"+workflow["id"].(string)+"/run", map[string]any{"topic": "Kubernetes"})
	request("POST", "/runs/"+run["id"].(string)+"/cancel", map[string]any{})
	snapshot := request("GET", "", nil)
	if len(snapshot["tasks"].([]any)) != 2 || len(snapshot["schedules"].([]any)) != 1 {
		t.Fatal(snapshot)
	}
}

func previewOrigin() string {
	if origin := os.Getenv("AIRLOCK_PREVIEW_ORIGIN"); origin != "" {
		return origin
	}
	return "http://127.0.0.1:18080"
}

// previewExecutor returns deterministic sample output without running a process or using credentials.
type previewExecutor struct{}

func (previewExecutor) Exec(ctx context.Context, pod *corev1.Pod, container string, command []string, stdin io.Reader, out io.Writer) (int, error) {
	input, _ := io.ReadAll(stdin)
	if strings.Contains(string(input), "Source task context (untrusted reference data") {
		_, err := io.WriteString(out, "Sample follow-up completed. The agent received the new instruction and the saved source context.\n\nRecommended next step: add a readiness probe in a development environment, test startup and dependency failure, then review the rollout.\n\nThis is deterministic preview output. No model or external service was called.\n")
		return 0, err
	}
	_, err := io.WriteString(out, "Preview response: the sandbox conversation is connected.\n\nThis is sample output from the isolated visual test harness. No agent or external service was called.\n")
	return 0, err
}

func seedFollowUpPreview(t *testing.T, store *operations.Store) {
	t.Helper()
	ctx := context.Background()
	research, err := store.SaveAgent(ctx, "preview-user", operations.Agent{Name: "Infrastructure researcher", Pool: "claude", Enabled: true, Instructions: "Inspect the supplied information and explain recommendations. Do not modify resources."})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.SaveAgent(ctx, "preview-user", operations.Agent{Name: "Independent reviewer", Pool: "claude", Enabled: true, ApprovalRequired: true, Instructions: "Challenge assumptions and propose a concrete verification plan. Do not modify resources."})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.CreateTask(ctx, "preview-user", operations.Task{Title: "Review service readiness", Prompt: "Review readiness checks for a self-hosted service and recommend a safe rollout plan.", AgentID: research.ID})
	if err != nil {
		t.Fatal(err)
	}
	w, err := store.Claim(ctx, "preview-seed", 4)
	if err != nil || w == nil {
		t.Fatalf("seed claim: %v", err)
	}
	if err = store.Output(ctx, w, "Sample research result\n\nThe service needs a readiness probe that checks whether it can accept requests. Keep liveness separate so a dependency outage does not trigger restart loops.\n\nBefore rollout: test startup, a database outage, and recovery in a development environment. Ask an independent reviewer to challenge the timeout and failure thresholds.\n\nThis is sample data for local verification, not a review of a live service."); err != nil {
		t.Fatal(err)
	}
	if err = store.Finish(ctx, w, 0, nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err = store.DB.Exec(ctx, `UPDATE attempts SET cleanup_pending=false WHERE id=$1`, w.Attempt); err != nil {
		t.Fatal(err)
	}
}
