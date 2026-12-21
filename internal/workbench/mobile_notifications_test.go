package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"

	"github.com/Lee-xeo/Claude-Cage/internal/cliconversation"
	"github.com/Lee-xeo/Claude-Cage/internal/mobilelink"
)

type notificationPhone struct {
	s                *Server
	session, project string
	unpair           context.CancelFunc
}

func pairedNotificationPhone(t *testing.T) notificationPhone {
	t.Helper()
	s := testServer(t)
	s.phones.activityOnly = true
	project := settledTempDir(t)
	s.preferences.Workspace = project
	shared := uuid.NewString()
	if _, err := s.mobileCLI.create(s.profile, project, shared); err != nil {
		t.Fatal(err)
	}
	s.terminals.sessions = map[string]*terminalSession{
		"a1b2c3d4e5f60708": {id: "a1b2c3d4e5f60708", title: "private-title", workspace: project, connectionID: "private-connection", sharedID: shared},
		"b1b2c3d4e5f60708": {id: "b1b2c3d4e5f60708", workspace: project, connectionID: "unshared"},
	}
	room, unpair := context.WithCancel(context.Background())
	t.Cleanup(unpair)
	s.phones.slots = []*phoneSlot{{roomCtx: room, roomProof: "paired"}}
	return notificationPhone{s, shared, project, unpair}
}

func (p notificationPhone) poll(cursor mobilelink.TaskEvents, proof string) *httptest.ResponseRecorder {
	path := "/api/mobile/cli/notifications"
	if cursor.Epoch != "" {
		path += fmt.Sprintf("?after=%d&epoch=%s", cursor.Seq, cursor.Epoch)
	}
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set(mobilelink.PhoneRoomHeader, proof)
	req = req.WithContext(context.WithValue(req.Context(), accountEpochKey{}, p.s.account.epoch))
	rec := httptest.NewRecorder()
	p.s.mobileNotificationPoll(rec, req)
	return rec
}

func (p notificationPhone) read(t *testing.T, cursor mobilelink.TaskEvents) mobilelink.TaskEvents {
	t.Helper()
	rec := p.poll(cursor, "paired")
	var reply mobilelink.TaskEvents
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &reply) != nil || !mobileID(reply.Epoch) || reply.Events == nil {
		t.Fatalf("invalid notification reply %d %s", rec.Code, rec.Body)
	}
	for _, secret := range []string{"private-connection", "private-title", "workspace", "tool", "prompt", "command", "title", `"id"`} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Errorf("unexpected notification field %q in %s", secret, rec.Body)
		}
	}
	return reply
}

func (p notificationPhone) emit(id, kind string) bool {
	return p.s.dispatchGuestNotification(guestChannelEvent{ID: "private-connection:" + id, Connection: "private-connection", Event: kind})
}

func TestMobileNotificationsRequireCurrentPairAndUnlock(t *testing.T) {
	p := pairedNotificationPhone(t)
	for _, proof := range []string{"", "other"} {
		if got := p.poll(mobilelink.TaskEvents{}, proof).Code; got != http.StatusForbidden {
			t.Errorf("invalid phone proof got %d", got)
		}
	}
	cursor := p.read(t, mobilelink.TaskEvents{})
	p.emit("old", "turn_completed")
	p.s.account.lock()
	if got := p.poll(cursor, "paired").Code; got != http.StatusLocked {
		t.Errorf("locked got %d", got)
	}
	p.s.account.setKey(make([]byte, 32))
	if got := p.read(t, cursor); got.Epoch == cursor.Epoch || len(got.Events) != 0 {
		t.Fatalf("replayed after unlock: %+v", got)
	}
}

func TestMobileNotificationsOnlyRouteAndStatus(t *testing.T) {
	p := pairedNotificationPhone(t)
	p.emit("old", "turn_completed")
	cursor := p.read(t, mobilelink.TaskEvents{})
	if len(cursor.Events) != 0 {
		t.Fatal("unexpected notification history")
	}
	if !p.s.dispatchGuestNotification(guestChannelEvent{ID: "desktop", Connection: "unshared", Event: "turn_completed"}) {
		t.Fatal("unshared terminal lost desktop event")
	}
	if !p.emit("1", "turn_completed") || p.emit("1", "turn_completed") || !p.emit("2", "approval_requested") {
		t.Fatal("desktop failed to deduplicate")
	}
	reply := p.read(t, cursor)
	if len(reply.Events) != 2 || reply.Events[0].SessionID != p.session || reply.Events[0].Kind != "turn_completed" || reply.Events[1].Kind != "approval_requested" || reply.Events[1].Seq != reply.Seq {
		t.Fatalf("unexpected events %+v", reply)
	}
	if retry := p.read(t, cursor); retry.Seq != reply.Seq || len(retry.Events) != 2 {
		t.Fatalf("retry lost cursor %+v", retry)
	}
}

func TestMobileNotificationsRecheckSessionBeforeDelivery(t *testing.T) {
	for _, reason := range []string{"archived", "deleting", "deleted", "revoked", "moved"} {
		t.Run(reason, func(t *testing.T) {
			p := pairedNotificationPhone(t)
			cursor := p.read(t, mobilelink.TaskEvents{})
			p.emit("1", "turn_completed")
			record, err := p.s.mobileCLI.record(p.s.profile, p.session)
			if err != nil {
				t.Fatal(err)
			}
			switch reason {
			case "archived":
				record.Archived = true
			case "deleting":
				record.Deleting = true
			case "deleted":
				record.Deleted, record.Purged = true, true
			case "revoked":
				p.s.preferences.Workspace = ""
			case "moved":
				record.Workspace = settledTempDir(t)
			}
			if err := writePrivate(mobileRecordPath(p.s.profile, p.session), record); err != nil {
				t.Fatal(err)
			}
			if reply := p.read(t, cursor); len(reply.Events) != 0 || reply.Seq <= cursor.Seq {
				t.Fatalf("inaccessible event should be skipped %+v", reply)
			}
		})
	}
}

func TestMobileNotificationsWaitingPhones(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
	}{{"event", 200}, {"timeout", 200}, {"lock", 423}, {"unpair", 403}} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := pairedNotificationPhone(t)
				cursor := p.read(t, mobilelink.TaskEvents{})
				start := time.Now()
				done := make(chan *httptest.ResponseRecorder, 2)
				for range 2 {
					go func() { done <- p.poll(cursor, "paired") }()
				}
				synctest.Wait()
				if len(done) != 0 {
					t.Fatal("idle poll did not wait")
				}
				switch tc.name {
				case "event":
					p.emit("wake", "turn_completed")
				case "lock":
					p.s.account.lock()
				case "unpair":
					p.unpair()
				case "timeout":
					time.Sleep(25 * time.Second)
				}
				for range 2 {
					rec := <-done
					if rec.Code != tc.status || (tc.name == "event") != strings.Contains(rec.Body.String(), p.session) {
						t.Fatalf("unexpected response %d %s", rec.Code, rec.Body)
					}
				}
				if tc.name != "timeout" && time.Since(start) > 0 {
					t.Fatal("waited for timeout after state change")
				}
			})
		})
	}
}

func TestMobileNotificationClientResyncAndRetry(t *testing.T) {
	p := pairedNotificationPhone(t)
	var phone mobilelink.NotificationCursor
	read := func(cursor mobilelink.TaskEvents) (mobilelink.TaskEvents, *mobilelink.Reply) {
		t.Helper()
		rec := p.poll(cursor, "paired")
		var batch mobilelink.TaskEvents
		if err := json.Unmarshal(rec.Body.Bytes(), &batch); err != nil {
			t.Fatal(err)
		}
		return batch, &mobilelink.Reply{Status: rec.Code, Body: rec.Body.Bytes()}
	}
	cursor, reply := read(mobilelink.TaskEvents{})
	if events, err := phone.Read(reply); err != nil || len(events) != 0 {
		t.Fatalf("unexpected initial sync: %v %v", events, err)
	}
	for i := range mobileNotificationCapacity + 3 {
		p.emit(fmt.Sprint(i), "turn_completed")
	}
	next, reply := read(cursor)
	events, err := phone.Read(reply)
	if err != nil || len(events) != mobileNotificationCapacity || events[0].Seq != 4 || events[len(events)-1].Seq != next.Seq {
		t.Fatalf("missed recent events: %d %v", len(events), err)
	}
	if events, err = phone.Read(reply); err != nil || len(events) != 0 {
		t.Fatalf("replayed on retry %v %v", events, err)
	}
	// Unknown kinds must not block a newer cursor or turn a withdrawal
	// into a completion. Legacy clients similarly skip the new event.
	p.emit("withdraw", mobilelink.ApprovalCleared)
	p.s.mobileNotifications.publish(mobilelink.TaskEvent{Kind: "future_kind", SessionID: p.session, Workspace: p.project})
	last, reply := read(next)
	events, err = phone.Read(reply)
	if err != nil || len(events) != 1 || events[0].Kind != mobilelink.ApprovalCleared || events[0].SessionID != p.session ||
		!strings.Contains(phone.Path(), fmt.Sprintf("after=%d&", last.Seq)) {
		t.Fatalf("unexpected cursor after withdrawal: %s %+v %v", phone.Path(), events, err)
	}
	_, _ = phone.Read(&mobilelink.Reply{Status: http.StatusLocked})
	if phone.Path() != mobilelink.NotificationPath {
		t.Fatal("retained cursor on account lock")
	}
}

func TestMobileApprovalWithdrawal(t *testing.T) {
	for _, result := range []string{"stop", "cancel", "timeout", "allow", "deny"} {
		t.Run(result, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := pairedNotificationPhone(t)
				cursor := p.read(t, mobilelink.TaskEvents{})
				m := &p.s.mobileCLI
				record, err := m.record(p.s.profile, p.session)
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				record.Turns = []mobileTurn{{ID: uuid.NewString(), Status: "running"}}
				turn := &record.Turns[0]
				run := &mobileRun{record: record, cancel: cancel, approvalGate: make(chan struct{}, 1)}
				m.active = map[string]*mobileRun{p.session: run}
				decision := make(chan bool, 1)
				go func() {
					decision <- p.s.awaitMobileDecision(ctx, run, turn, cliconversation.PermissionRequest{Tool: "test", Input: []byte("{}")})
				}()
				synctest.Wait()
				first := p.read(t, cursor)
				if len(first.Events) != 1 || first.Events[0].Kind != "approval_requested" {
					t.Fatal("missing approval")
				}
				switch result {
				case "stop":
					if _, err := p.s.stopMobileTurn(p.session, turn.ID); err != nil {
						t.Fatal(err)
					}
				case "cancel":
					cancel()
				case "timeout":
					time.Sleep(10 * time.Minute)
				default:
					body, _ := json.Marshal(map[string]any{"request_id": turn.ID, "approval_id": turn.Approval.ID, "allow": result == "allow"})
					w := request(p.s, "POST", "/api/mobile/cli/sessions/"+p.session+"/approval", p.s.origin, string(body), true)
					if w.Code != 200 {
						t.Fatal(w.Code)
					}
				}
				if <-decision != (result == "allow") || run.pending != nil || turn.Approval != nil {
					t.Fatal("wrong decision or retained approval")
				}
				last := p.read(t, first)
				if len(last.Events) != 1 || last.Events[0].Kind != mobilelink.ApprovalCleared || last.Events[0].SessionID != p.session || last.Events[0].Status != "" {
					t.Fatalf("expected a single silent withdrawal: %+v", last.Events)
				}
			})
		})
	}
}

func TestSharedApprovalWithdrawalIsMobileOnly(t *testing.T) {
	p := pairedNotificationPhone(t)
	cursor := p.read(t, mobilelink.TaskEvents{})
	p.emit("approval:one", "approval_requested")
	desktop, unsubscribe := p.s.notifications.subscribe()
	defer unsubscribe()
	if !p.emit("cleared:one", mobilelink.ApprovalCleared) || p.emit("cleared:one", mobilelink.ApprovalCleared) {
		t.Fatal("withdrawal was lost or replayed")
	}
	if len(desktop) != 0 {
		t.Fatal("withdrawal triggered a desktop alert")
	}
	reply := p.read(t, cursor)
	if len(reply.Events) != 2 || reply.Events[1].Kind != mobilelink.ApprovalCleared || reply.Events[1].SessionID != p.session {
		t.Fatalf("unexpected shared withdrawal %+v", reply)
	}
}
