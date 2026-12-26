package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"

	"xui/database"
	"xui/database/model"
	"xui/web/entity"
	"xui/web/session"
)

func TestCleanupSyncTasksEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	if err := database.InitDB(filepath.Join(t.TempDir(), "cleanup.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.CloseDB)
	db := database.GetDB()
	for _, status := range []string{"pending", "abandoned", "done"} {
		if err := db.Create(&model.SyncTask{NodeID: 1, AccountID: 2, Kind: "reset", Status: status, OperationID: status}).Error; err != nil {
			t.Fatal(err)
		}
	}
	engine := gin.New()
	engine.POST("/xui/server/tasks/cleanup", (&ServerManagementController{}).cleanupTasks)

	call := func(body string) entity.Msg {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/xui/server/tasks/cleanup", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		engine.ServeHTTP(w, req)
		var msg entity.Msg
		if err := json.Unmarshal(w.Body.Bytes(), &msg); err != nil {
			t.Fatalf("invalid response %q: %v", w.Body.String(), err)
		}
		return msg
	}
	remaining := func() int64 {
		var count int64
		if err := db.Model(&model.SyncTask{}).Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		return count
	}

	msg := call(`{"scope":"abandoned"}`)
	if !msg.Success {
		t.Fatalf("abandoned cleanup failed: %s", msg.Msg)
	}
	if removed, ok := msg.Obj.(float64); !ok || removed != 1 {
		t.Fatalf("abandoned cleanup removed=%v, want 1", msg.Obj)
	}
	if remaining() != 2 {
		t.Fatalf("abandoned cleanup removed the wrong rows: %d left", remaining())
	}

	msg = call(`{"scope":"all"}`)
	if !msg.Success {
		t.Fatalf("all cleanup failed: %s", msg.Msg)
	}
	if remaining() != 0 {
		t.Fatalf("all cleanup left %d rows", remaining())
	}

	msg = call(`{"scope":"bogus"}`)
	if msg.Success {
		t.Fatal("invalid scope should be rejected")
	}
}

// 受限账号（端口号登录）不得清理同步任务：新路由必须留在 checkRestricted 白名单之外。
func TestRestrictedLoginDeniedOnSyncTaskCleanup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("test-secret"))))
	engine.Use(func(c *gin.Context) {
		c.Set("base_path", "/")
		if err := session.SetLoginInboundId(c, 7); err != nil {
			t.Fatal(err)
		}
		c.Next()
	})
	engine.Use((&XUIController{}).checkRestricted)
	engine.POST("/xui/server/tasks/cleanup", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/xui/server/tasks/cleanup", strings.NewReader(`{"scope":"all"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	engine.ServeHTTP(w, req)
	if strings.TrimSpace(w.Body.String()) == "ok" {
		t.Fatalf("restricted session reached sync task cleanup: %s", w.Body.String())
	}
}
