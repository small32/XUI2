package service

import (
	"path/filepath"
	"testing"
	"xui/database"
	"xui/database/model"
)

func TestCleanupSyncTasksScopes(t *testing.T) {
	if err := database.InitDB(filepath.Join(t.TempDir(), "cleanup.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.CloseDB)
	db := database.GetDB()
	seed := func() {
		if err := db.Where("1 = 1").Delete(&model.SyncTask{}).Error; err != nil {
			t.Fatal(err)
		}
		for _, status := range []string{"pending", "abandoned", "done", "inflight"} {
			if err := db.Create(&model.SyncTask{NodeID: 1, AccountID: 2, Kind: "reset", Status: status, OperationID: status}).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	countByStatus := func(status string) int64 {
		var count int64
		if err := db.Model(&model.SyncTask{}).Where("status = ?", status).Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		return count
	}
	s := new(ServerManagementService)

	seed()
	if removed, err := s.CleanupSyncTasks("bogus"); err == nil || removed != 0 {
		t.Fatalf("invalid scope should fail without deleting: removed=%d err=%v", removed, err)
	}
	var total int64
	if err := db.Model(&model.SyncTask{}).Count(&total).Error; err != nil || total != 4 {
		t.Fatalf("invalid scope changed tasks: total=%d err=%v", total, err)
	}

	// 只清理已放弃的任务，其余状态保持不变。
	removed, err := s.CleanupSyncTasks("abandoned")
	if err != nil || removed != 1 {
		t.Fatalf("abandoned cleanup: removed=%d err=%v", removed, err)
	}
	if countByStatus("abandoned") != 0 || countByStatus("pending") != 1 || countByStatus("done") != 1 || countByStatus("inflight") != 1 {
		t.Fatal("abandoned cleanup removed the wrong rows")
	}

	// 清理全部记录。
	removed, err = s.CleanupSyncTasks("all")
	if err != nil || removed != 3 {
		t.Fatalf("all cleanup: removed=%d err=%v", removed, err)
	}
	if err := db.Model(&model.SyncTask{}).Count(&total).Error; err != nil || total != 0 {
		t.Fatalf("all cleanup left rows: total=%d err=%v", total, err)
	}
}
