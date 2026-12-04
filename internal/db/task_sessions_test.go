package db

import (
	"errors"
	"testing"
)

func TestSessionLinksManual(t *testing.T) {
	d := newTestDB(t)
	root, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	tk := mustTask(t, d, pr.ID, owner.ID, "关联")
	repo := d.mustCreateRepo(t, "github.com/o/r")
	peerTr := d.mustCreateTranscript(t, repo, peer.ID)
	outsiderTr := d.mustCreateTranscript(t, repo, outsider.ID)

	// 只有上传者本人能关联，而且必须是项目成员
	if _, err := d.LinkSessionForUser(owner.ID, tk.ID, peerTr); !errors.Is(err, ErrNotFound) {
		t.Errorf("linking someone else's session: got %v", err)
	}
	if _, err := d.LinkSessionForUser(outsider.ID, tk.ID, outsiderTr); !errors.Is(err, ErrNotFound) {
		t.Errorf("non-member link: got %v", err)
	}
	created, err := d.LinkSessionForUser(peer.ID, tk.ID, peerTr)
	if err != nil || !created {
		t.Fatalf("LinkSessionForUser = %v, %v", created, err)
	}
	if created, err = d.LinkSessionForUser(peer.ID, tk.ID, peerTr); err != nil || created {
		t.Fatalf("second link should be a no-op: %v, %v", created, err)
	}

	// D12 默认：owner 是项目管理员，但没有这个仓库的 ACL，看得到「另有 1 个」，看不到内容
	visible, hidden, err := d.ListTaskSessionsForUser(owner.ID, tk.ID)
	if err != nil || len(visible) != 0 || hidden != 1 {
		t.Fatalf("owner without consent: %d visible, %d hidden, %v", len(visible), hidden, err)
	}
	if visible, _, _ = d.ListTaskSessionsForUser(root.ID, tk.ID); len(visible) != 1 || visible[0].TranscriptID != peerTr || visible[0].How != "manual" {
		t.Errorf("site admin sees: %+v", visible)
	}
	mustExec(t, d, `UPDATE projects SET link_consent = 1 WHERE id = ?`, pr.ID)
	if visible, hidden, _ = d.ListTaskSessionsForUser(owner.ID, tk.ID); len(visible) != 1 || hidden != 0 {
		t.Errorf("owner with consent: %d visible, %d hidden", len(visible), hidden)
	}

	// 解除：上传者本人或项目管理员；写墓碑
	if err := d.UnlinkSessionForUser(outsider.ID, tk.ID, peerTr); !errors.Is(err, ErrNotFound) {
		t.Errorf("outsider unlink: got %v", err)
	}
	if err := d.UnlinkSessionForUser(owner.ID, tk.ID, peerTr); err != nil {
		t.Fatal(err)
	}
	if visible, hidden, _ = d.ListTaskSessionsForUser(peer.ID, tk.ID); len(visible) != 0 || hidden != 0 {
		t.Errorf("after unlink: %d visible, %d hidden", len(visible), hidden)
	}
	if err := d.UnlinkSessionForUser(peer.ID, tk.ID, peerTr); !errors.Is(err, ErrNotFound) {
		t.Errorf("unlinking twice: got %v", err)
	}
	// 重新关联会清掉墓碑
	if created, err = d.LinkSessionForUser(peer.ID, tk.ID, peerTr); err != nil || !created {
		t.Errorf("re-link after unlink = %v, %v", created, err)
	}
}

func TestLinkTaskMarkers(t *testing.T) {
	d := newTestDB(t)
	root, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	mustTask(t, d, pr.ID, owner.ID, "标记关联") // T-1
	theirs := mustProject(t, d, outsider)
	mustTask(t, d, theirs.ID, outsider.ID, "圈外人的任务") // T-2
	repo := d.mustCreateRepo(t, "github.com/o/r")
	ownerTr := d.mustCreateTranscript(t, repo, owner.ID)
	peerTr := d.mustCreateTranscript(t, repo, peer.ID)
	outsiderTr := d.mustCreateTranscript(t, repo, outsider.ID)
	rootTr := d.mustCreateTranscript(t, repo, root.ID)

	linked, err := d.LinkTaskMarkers(owner.ID, ownerTr, []string{"T-1"})
	if err != nil || len(linked) != 1 || linked[0] != "T-1" {
		t.Fatalf("LinkTaskMarkers = %q, %v", linked, err)
	}
	if linked, _ = d.LinkTaskMarkers(owner.ID, ownerTr, []string{"T-1"}); len(linked) != 0 {
		t.Errorf("re-upload must not link twice: %q", linked)
	}
	// 上传者是成员才关联；站点 admin 不算成员
	if linked, _ := d.LinkTaskMarkers(peer.ID, peerTr, []string{"T-1"}); len(linked) != 1 {
		t.Errorf("member: %q", linked)
	}
	if linked, _ := d.LinkTaskMarkers(outsider.ID, outsiderTr, []string{"T-1"}); len(linked) != 0 {
		t.Errorf("non-member: %q", linked)
	}
	if linked, _ := d.LinkTaskMarkers(root.ID, rootTr, []string{"T-1"}); len(linked) != 0 {
		t.Errorf("site admin who is not a member: %q", linked)
	}
	// 不存在的任务、非法的 id：静默忽略
	if linked, _ := d.LinkTaskMarkers(owner.ID, ownerTr, []string{"T-999", "bad"}); len(linked) != 0 {
		t.Errorf("unknown ids: %q", linked)
	}
	// 墓碑：解除过的关联不会被同一条标记加回来
	if err := d.UnlinkSessionForUser(owner.ID, "T-1", ownerTr); err != nil {
		t.Fatal(err)
	}
	if linked, _ := d.LinkTaskMarkers(owner.ID, ownerTr, []string{"T-1"}); len(linked) != 0 {
		t.Errorf("tombstone must be respected: %q", linked)
	}
	// 已归档的项目不再接受关联
	if err := d.ArchiveProject(pr.ID, owner.ID); err != nil {
		t.Fatal(err)
	}
	lateTr := d.mustCreateTranscript(t, repo, peer.ID)
	if linked, _ := d.LinkTaskMarkers(peer.ID, lateTr, []string{"T-1"}); len(linked) != 0 {
		t.Errorf("archived project: %q", linked)
	}
	// 一个会话里有两个标记：各挂各的
	bothTr := d.mustCreateTranscript(t, repo, outsider.ID)
	if linked, _ := d.LinkTaskMarkers(outsider.ID, bothTr, []string{"T-1", "T-2"}); len(linked) != 1 || linked[0] != "T-2" {
		t.Errorf("two markers, one project is not ours: %q", linked)
	}
}
