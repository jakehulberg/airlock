package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jakehulberg/airlock/internal/api"
	"github.com/jakehulberg/airlock/internal/operations"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	ktesting "k8s.io/client-go/testing"
)

type chatExecutor struct{ pods, prompts, commands []string }

func (e *chatExecutor) Exec(ctx context.Context, pod *corev1.Pod, container string, cmd []string, in io.Reader, out io.Writer) (int, error) {
	b, _ := io.ReadAll(in)
	e.pods = append(e.pods, pod.Name)
	e.prompts = append(e.prompts, string(b))
	e.commands = append(e.commands, strings.Join(cmd, " "))
	_, err := io.WriteString(out, "A response saved in this session.")
	return 0, err
}
func TestChatHTTPKeepsSessionAcrossRepliesAndRestart(t *testing.T) {
	ctx := context.Background()
	store := operationStore(t)
	p := pool("claude", nil)
	p.SetAnnotations(map[string]string{AnnotationChatCommand: "claude --continue"})
	sb, dyn, kube := newSandboxes(t, p)
	sb.Now = nil
	dyn.PrependReactor("create", "sandboxclaims", func(action ktesting.Action) (bool, runtime.Object, error) {
		u := action.(ktesting.CreateAction).GetObject().(*unstructured.Unstructured)
		u.SetUID("claim")
		u.Object["status"] = map[string]any{"sandbox": map[string]any{"name": u.GetName()}, "conditions": []any{map[string]any{"type": "Ready", "status": "True"}}}
		sandbox := &unstructured.Unstructured{Object: map[string]any{"apiVersion": SandboxGVR.GroupVersion().String(), "kind": "Sandbox", "metadata": map[string]any{"name": u.GetName(), "namespace": ns}}}
		if err := dyn.Tracker().Create(SandboxGVR, sandbox, ns); err != nil {
			t.Fatal(err)
		}
		if _, err := kube.CoreV1().Pods(ns).Create(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: u.GetName(), Namespace: ns, UID: "same-pod"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		return false, nil, nil
	})
	a, err := store.SaveAgent(ctx, "owner", operations.Agent{Name: "Reviewer", Pool: "claude", Instructions: "Review carefully.", Enabled: true, ApprovalRequired: true})
	if err != nil {
		t.Fatal(err)
	}
	executor := &chatExecutor{}
	tasks := &Tasks{Store: store, Sandboxes: sb, Executor: executor, Command: []string{"default"}, Timeout: time.Minute, MaxOutput: 1 << 20, MaxTasks: 100}
	server := &Server{Store: store, Sandboxes: sb, Tasks: tasks, Token: "test", Log: slog.New(slog.DiscardHandler)}
	h := server.Handler()
	request := func(owner, method, path string, body any, status int) []byte {
		t.Helper()
		b, _ := json.Marshal(body)
		r := httptest.NewRequest(method, path, bytes.NewReader(b))
		r.Header.Set("Authorization", "Bearer test")
		r.Header.Set(api.HeaderUser, owner)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	b := request("owner", "POST", "/v1/chats", operations.CreateChat{Title: "Review deployment", AgentID: a.ID, IdempotencyKey: "one"}, 200)
	var chat operations.Chat
	if err = json.Unmarshal(b, &chat); err != nil {
		t.Fatal(err)
	}
	base := "/v1/chats/" + chat.ID
	request("other", "GET", base, nil, 404)
	request("owner", "POST", base+"/prepare", nil, 200)
	request("owner", "POST", base+"/prepare", nil, 200)
	request("owner", "POST", base+"/messages", api.CreateTask{Prompt: "First"}, 409)
	request("owner", "POST", "/v1/claims/"+chat.ClaimName+"/tasks", api.CreateTask{Prompt: "Bypass"}, 409)
	request("owner", "POST", base+"/messages", api.CreateTask{Prompt: "First", Approved: true}, 201)
	tasks.wg.Wait()
	if _, err = sb.Get(ctx, "owner", chat.ClaimName); err != nil {
		t.Fatal("first reply destroyed sandbox", err)
	}
	// A process restart must recover the transcript and allow another completed turn.
	if err = tasks.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	request("owner", "POST", base+"/messages", api.CreateTask{Prompt: "Second", Approved: true}, 201)
	tasks.wg.Wait()
	if len(executor.pods) != 2 || executor.pods[0] != executor.pods[1] || !strings.Contains(executor.prompts[1], "Review carefully.") || !strings.Contains(executor.commands[1], "--continue") {
		t.Fatalf("continuity: %+v", executor)
	}
	var view chatView
	json.Unmarshal(request("owner", "GET", base, nil, 200), &view)
	if len(view.Messages) != 2 || !view.CanSend || view.Messages[0].Prompt != "Second" {
		t.Fatalf("view: %+v", view)
	}
	if _, err = store.DB.Exec(ctx, "UPDATE chat_sessions SET expires_at=now()-interval '1 minute' WHERE id=$1", chat.ID); err != nil {
		t.Fatal(err)
	}
	request("owner", "POST", base+"/messages", api.CreateTask{Prompt: "Too late", Approved: true}, 409)
	request("owner", "POST", base+"/prepare", nil, 409)
	json.Unmarshal(request("owner", "GET", base, nil, 200), &view)
	if view.CanSend || view.State != "expired" || len(view.Messages) != 2 {
		t.Fatal("expired session", view)
	}
	request("owner", "POST", base+"/end", nil, 200)
	if _, err = sb.Get(ctx, "owner", chat.ClaimName); err == nil {
		t.Fatal("end retained claim")
	}
	json.Unmarshal(request("owner", "GET", base, nil, 200), &view)
	if view.CanSend || view.State != "ended" || len(view.Messages) != 2 {
		t.Fatalf("ended view: %+v", view)
	}
	request("owner", "POST", base+"/prepare", nil, 409)
	request("owner", "POST", base+"/end", nil, http.StatusOK)
}
