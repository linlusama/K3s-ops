package executor

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/jobstore"
)

// newTestExecutor 构造仅含审批依赖的最小 Executor（不触碰集群）。
func newTestExecutor(t *testing.T) (*Executor, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := jobstore.Open(filepath.Join(dir, "jobs.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	lg, err := audit.Open(filepath.Join(dir, "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lg.Close() })
	return &Executor{Store: st, Audit: lg, Approvable: map[string]func(jobID, actor string){}}, dir
}

func newPendingJob(t *testing.T, e *Executor, id, actor string) {
	t.Helper()
	j := &jobstore.Job{ID: id, Type: "node-drain", Actor: actor, Target: "node/x",
		Stages: []jobstore.Stage{{Name: "preflight"}}}
	if err := e.Store.Create(j); err != nil {
		t.Fatal(err)
	}
	e.Store.SetState(id, jobstore.StatePendingApproval, "等待审批")
}

func TestApproveRequiresDifferentUser(t *testing.T) {
	e, _ := newTestExecutor(t)
	newPendingJob(t, e, "drain-1", "alice")

	// 发起人自己审批 → 拒绝
	if err := e.Approve("drain-1", "alice"); err == nil {
		t.Fatal("发起人自批应被拒绝")
	}
	// 另一人审批 → 通过并执行闭包
	called := make(chan string, 1)
	e.RegisterApprovable("drain-1", func(id, actor string) { called <- actor })
	if err := e.Approve("drain-1", "bob"); err != nil {
		t.Fatalf("bob 审批应通过: %v", err)
	}
	select {
	case actor := <-called:
		if actor != "bob" {
			t.Fatalf("闭包应收到 bob，收到 %s", actor)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("审批后闭包未被调用")
	}
	j, _ := e.Store.Get("drain-1")
	if j.ApprovedBy != "bob" {
		t.Fatalf("ApprovedBy 应为 bob，实际 %q", j.ApprovedBy)
	}
	// 重复审批 → 拒绝（已非 pending）
	if err := e.Approve("drain-1", "carol"); err == nil {
		t.Fatal("重复审批应被拒绝")
	}
}

func TestReject(t *testing.T) {
	e, _ := newTestExecutor(t)
	newPendingJob(t, e, "drain-2", "alice")
	if err := e.Reject("drain-2", "alice", ""); err == nil {
		t.Fatal("发起人自拒应被拒绝")
	}
	if err := e.Reject("drain-2", "bob", "窗口不合适"); err != nil {
		t.Fatalf("bob 拒绝应通过: %v", err)
	}
	j, _ := e.Store.Get("drain-2")
	if j.State != jobstore.StateCancelled {
		t.Fatalf("拒绝后状态应为 cancelled，实际 %s", j.State)
	}
	if j.Result != "被 bob 拒绝：窗口不合适" {
		t.Fatalf("拒绝原因未落档: %q", j.Result)
	}
}

func TestApproveAfterRestartDrainRebuildable(t *testing.T) {
	// 模拟重启：Approvable map 为空时，drain 任务审批后标记可重建（本测试验证错误路径文案）
	dir := t.TempDir()
	st, err := jobstore.Open(filepath.Join(dir, "jobs.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	lg, _ := audit.Open(filepath.Join(dir, "a.jsonl"))
	// 注意：不注册 Approvable，模拟重启后闭包丢失
	e := &Executor{Store: st, Audit: lg, Approvable: map[string]func(jobID, actor string){}}
	j := &jobstore.Job{ID: "drain-3", Type: "node-join", Actor: "alice", Target: "node/y", Stages: []jobstore.Stage{}}
	if err := st.Create(j); err != nil {
		t.Fatal(err)
	}
	st.SetState("drain-3", jobstore.StatePendingApproval, "")
	// join 类型闭包丢失 → 引导重提
	if err := e.Approve("drain-3", "bob"); err != nil {
		t.Fatalf("审批本身应成功: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	got, _ := st.Get("drain-3")
	if got.State != jobstore.StateFailedPreflight || got.Result == "" {
		t.Fatalf("join 闭包丢失应标记 failed_preflight 并给出重提指引，实际 %s / %q", got.State, got.Result)
	}
	_ = os.Remove(filepath.Join(dir, "a.jsonl"))
}
