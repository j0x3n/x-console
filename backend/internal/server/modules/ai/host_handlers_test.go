package ai_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/j0x3n/x-console/backend/internal/server/contracts"
	"github.com/j0x3n/x-console/backend/internal/server/module"
	"github.com/j0x3n/x-console/backend/internal/server/modules/ai"
	"github.com/j0x3n/x-console/backend/internal/server/modules/ai/api"
	"github.com/j0x3n/x-console/backend/internal/server/testutil"
)

func TestHostConversationAndPermission(t *testing.T) {
	env := testutil.New(t)
	if status, _ := env.Do("GET", "/ai/host-agent/missing/conversations", nil, nil); status != 404 {
		t.Fatalf("missing host: %d", status)
	}
	hostID := env.Agent("server", nil, nil)
	path := "/ai/host-agent/" + hostID + "/conversations"
	var created api.Conversation
	env.MustDo("POST", path, map[string]any{"title": "检查磁盘"}, &created)
	if created.HostId == nil || *created.HostId != hostID || created.Permission == nil || *created.Permission != api.Confirm {
		t.Fatalf("created: %+v", created)
	}
	var floating []api.Conversation
	env.MustDo("GET", "/ai/conversations", nil, &floating)
	if len(floating) != 0 {
		t.Fatalf("host conversation leaked into floating list: %+v", floating)
	}
	var listed []api.Conversation
	env.MustDo("GET", path, nil, &listed)
	if len(listed) != 1 || listed[0].Id != created.Id {
		t.Fatalf("host list: %+v", listed)
	}
	permissionPath := fmt.Sprintf("/ai/conversations/%d/permission", created.Id)
	env.MustDo("PUT", permissionPath, map[string]any{"mode": "read_auto"}, nil)
	var detail api.ConversationDetail
	env.MustDo("GET", fmt.Sprintf("/ai/conversations/%d", created.Id), nil, &detail)
	if detail.Conversation.Permission == nil || *detail.Conversation.Permission != api.ReadAuto {
		t.Fatalf("detail permission: %+v", detail.Conversation)
	}
	if status, _ := env.Do("PUT", permissionPath, map[string]any{"mode": "invalid"}, nil); status != 400 {
		t.Fatalf("invalid mode: %d", status)
	}
	var floatingCreated api.Conversation
	env.MustDo("POST", "/ai/conversations", map[string]any{}, &floatingCreated)
	if status, _ := env.Do("PUT", fmt.Sprintf("/ai/conversations/%d/permission", floatingCreated.Id), map[string]any{"mode": "read_auto"}, nil); status != http.StatusBadRequest {
		t.Fatalf("floating permission: %d", status)
	}
}

// B268: all_auto does not expire, and the mode chosen last is the default of
// new machine conversations.
func TestHostAllAutoStaysAndIsRemembered(t *testing.T) {
	env := testutil.New(t)
	svc, ok := module.Lookup[contracts.LLM](env.App.Deps.Registry, contracts.LLMKey)
	if !ok {
		t.Fatal("AI module missing")
	}
	hostID := env.Agent("server", nil, nil)
	list := "/ai/host-agent/" + hostID + "/conversations"
	var first, second api.Conversation
	env.MustDo("POST", list, map[string]any{}, &first)
	env.MustDo("POST", list, map[string]any{}, &second)
	path := fmt.Sprintf("/ai/conversations/%d", first.Id)
	env.Elevate()
	env.MustDo("PUT", path+"/permission", map[string]any{"mode": "all_auto"}, nil)
	svc.(*ai.Module).SetNowForTest(func() time.Time { return time.Now().Add(1000 * time.Hour) })
	var detail api.ConversationDetail
	env.MustDo("GET", path, nil, &detail)
	if *detail.Conversation.Permission != api.AllAuto {
		t.Fatalf("after a long time: %v", *detail.Conversation.Permission)
	}

	if _, err := env.App.Deps.DB.Exec("UPDATE sessions SET elevated_until=NULL"); err != nil {
		t.Fatal(err)
	}
	var settings api.AiModelSettings
	env.MustDo("GET", "/ai/model-settings", nil, &settings)
	if *settings.DefaultHostPermission != api.AllAuto || *settings.DefaultPermission == api.AiPermissionAll {
		t.Fatalf("defaults: %v %v", *settings.DefaultHostPermission, *settings.DefaultPermission)
	}
	var created api.Conversation
	env.MustDo("POST", list, map[string]any{}, &created)
	if *created.Permission != api.AllAuto {
		t.Fatalf("new conversation: %v", *created.Permission)
	}
	env.MustDo("PUT", fmt.Sprintf("/ai/conversations/%d/permission", second.Id), map[string]any{"mode": "all_auto"}, nil)

	// Going down needs nothing; going up again does.
	env.MustDo("PUT", path+"/permission", map[string]any{"mode": "confirm"}, nil)
	env.MustDo("POST", list, map[string]any{}, &created)
	if *created.Permission != api.Confirm {
		t.Fatalf("after going down: %v", *created.Permission)
	}
	if status, _ := env.Do("PUT", path+"/permission", map[string]any{"mode": "all_auto"}, nil); status != 403 {
		t.Fatalf("up again: %d", status)
	}
}

// Conversations switched before B268 carry an end time, which no longer counts.
func TestHostOldAllAutoStaysValid(t *testing.T) {
	env := testutil.New(t)
	hostID := env.Agent("server", nil, nil)
	var c api.Conversation
	env.MustDo("POST", "/ai/host-agent/"+hostID+"/conversations", map[string]any{}, &c)
	if _, err := env.App.Deps.DB.Exec("UPDATE ai_conversations SET host_permission='all_auto',host_permission_until=? WHERE id=?", time.Now().Add(-time.Hour), c.Id); err != nil {
		t.Fatal(err)
	}
	var detail api.ConversationDetail
	env.MustDo("GET", fmt.Sprintf("/ai/conversations/%d", c.Id), nil, &detail)
	if *detail.Conversation.Permission != api.AllAuto {
		t.Fatalf("old row: %v", *detail.Conversation.Permission)
	}
}

func TestHostPermissionSurvivesModuleRestart(t *testing.T) {
	env := testutil.New(t)
	hostID := env.Agent("server", nil, nil)
	var created api.Conversation
	env.MustDo("POST", "/ai/host-agent/"+hostID+"/conversations", map[string]any{"mode": "read_auto"}, &created)
	env.MustDo("PUT", fmt.Sprintf("/ai/conversations/%d/permission", created.Id), map[string]any{"mode": "confirm"}, nil)
	env.MustDo("PUT", fmt.Sprintf("/ai/conversations/%d/permission", created.Id), map[string]any{"mode": "read_auto"}, nil)
	fresh, err := ai.New(env.App.Deps)
	if err != nil {
		t.Fatal(err)
	}
	read := func() api.ConversationDetail {
		rr := httptest.NewRecorder()
		fresh.(*ai.Module).GetAiConversation(rr, httptest.NewRequest("GET", "/", nil), created.Id)
		if rr.Code != 200 {
			t.Fatalf("重启后读取：%d %s", rr.Code, rr.Body)
		}
		var detail api.ConversationDetail
		if err := json.Unmarshal(rr.Body.Bytes(), &detail); err != nil {
			t.Fatal(err)
		}
		return detail
	}
	if detail := read(); detail.Conversation.Permission == nil || *detail.Conversation.Permission != api.ReadAuto {
		t.Fatalf("重启后权限：%+v", detail.Conversation)
	}
	env.Elevate()
	env.MustDo("PUT", fmt.Sprintf("/ai/conversations/%d/permission", created.Id), map[string]any{"mode": "all_auto"}, nil)
	fresh.(*ai.Module).SetNowForTest(func() time.Time { return time.Now().Add(1000 * time.Hour) })
	if detail := read(); detail.Conversation.Permission == nil || *detail.Conversation.Permission != api.AllAuto {
		t.Fatalf("重启后全部自动：%+v", detail.Conversation)
	}
}

func TestHostCreatePermissionValidationAndElevation(t *testing.T) {
	env := testutil.New(t)
	hostID := env.Agent("server", nil, nil)
	if _, err := env.App.Deps.DB.Exec("UPDATE sessions SET elevated_until=NULL"); err != nil {
		t.Fatal(err)
	}
	path := "/ai/host-agent/" + hostID + "/conversations"
	for _, tc := range []struct {
		mode   string
		status int
	}{{"invalid", 400}, {"all_auto", 403}} {
		if status, _ := env.Do("POST", path, map[string]any{"mode": tc.mode}, nil); status != tc.status {
			t.Fatalf("%s：%d", tc.mode, status)
		}
	}
	env.Elevate()
	var created api.Conversation
	env.MustDo("POST", path, map[string]any{"mode": "all_auto"}, &created)
	if created.Permission == nil || *created.Permission != api.AllAuto {
		t.Fatalf("创建权限：%+v", created)
	}
}
