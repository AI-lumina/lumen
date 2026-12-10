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
	folder := `~\code\lumen`
	peerTr := d.mustCreateTranscriptInFolder(t, peer.ID, &folder, 1000)
	ownerTr := d.mustCreateTranscriptInFolder(t, owner.ID, &folder, 1000)
	outsiderTr := d.mustCreateTranscriptInFolder(t, outsider.ID, &folder, 1000)

	// 会话归属项目是关联的前提：peer 还没把这个目录关联到项目，也挂不上。
	if _, err := d.LinkSessionForUser(peer.ID, tk.ID, peerTr); !errors.Is(err, ErrNotFound) {
		t.Errorf("link before the folder is associated: got %v", err)
	}
	if err := d.AddProjectFolder(pr.ID, peer.ID, folder); err != nil {
		t.Fatal(err)
	}

	// 只有上传者本人能关联，而且必须是项目成员。同一个目录下 owner 没做关联，
	// 他的会话不归属项目——按人关联，不按路径。
	if _, err := d.LinkSessionForUser(owner.ID, tk.ID, peerTr); !errors.Is(err, ErrNotFound) {
		t.Errorf("linking someone else's session: got %v", err)
	}
	if _, err := d.LinkSessionForUser(peer.ID, tk.ID, ownerTr); !errors.Is(err, ErrNotFound) {
		t.Errorf("a folder associated by someone else must not cover my sessions: got %v", err)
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

	// D12 默认：owner 是项目管理员，但这条会话没有任何别的可见性来源（没分享、没开
	// 「关联即同意」），看得到「另有 1 个」，看不到内容。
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

	// 解除：上传者本人或项目管理员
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

	// 解除目录关联之后已挂好的任务关联原样保留；但要再挂别的会话，得先把目录重新关联回来。
	if err := d.RemoveProjectFolder(pr.ID, peer.ID, mustFolderID(t, d, pr.ID, peer.ID, folder)); err != nil {
		t.Fatal(err)
	}
	if visible, _, _ = d.ListTaskSessionsForUser(peer.ID, tk.ID); len(visible) != 1 {
		t.Errorf("removing the folder association must keep existing task links: %+v", visible)
	}
	peerTr2 := d.mustCreateTranscriptInFolder(t, peer.ID, &folder, 1100)
	if _, err := d.LinkSessionForUser(peer.ID, tk.ID, peerTr2); !errors.Is(err, ErrNotFound) {
		t.Errorf("link after the folder association was removed: got %v", err)
	}
}
