package database

import (
	"path/filepath"
	"testing"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"xui/database/model"
)

// closeGorm 关闭测试里直接打开的连接：InitDB 管的全局句柄由 CloseDB 收尾，
// 但构造旧库用的临时连接不归它管，Windows 下不关会让 TempDir 清理失败。
func closeGorm(t *testing.T, g *gorm.DB) {
	t.Helper()
	sqlDB, err := g.DB()
	if err != nil {
		return
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
}

func TestInitDBProvisionsFixedAdministrators(t *testing.T) {
	path := filepath.Join(t.TempDir(), "xui.db")
	if err := InitDB(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(CloseDB)
	pwd, err := defaultAdminPassword()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{model.AdminUsername, model.RootUsername, model.SuperAdminUsername} {
		var user model.User
		if err := db.Where("username = ?", name).First(&user).Error; err != nil {
			t.Fatal(err)
		}
		if name != model.AdminUsername {
			if user.Password == pwd || bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(pwd)) != nil {
				t.Fatalf("%s 初始密码未正确哈希存储", name)
			}
			if !user.MustChangePassword {
				t.Fatalf("%s 首次登录必须修改初始密码", name)
			}
		}
	}
	if err := InitDB(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(CloseDB)
	var count int64
	if err := db.Model(&model.User{}).Where("username IN ?", []string{model.AdminUsername, model.RootUsername, model.SuperAdminUsername}).Count(&count).Error; err != nil || count != 3 {
		t.Fatalf("重复初始化不应重复创建管理员: count=%d err=%v", count, err)
	}
}

func TestInitDBFlagsExistingDefaultCredential(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-default.db")
	legacy, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	closeGorm(t, legacy)
	if err := legacy.AutoMigrate(&model.User{}); err != nil {
		t.Fatal(err)
	}
	pwd, err := defaultAdminPassword()
	if err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(pwd), 12)
	if err != nil {
		t.Fatal(err)
	}
	if err := legacy.Create(&model.User{Username: model.RootUsername, Password: string(hash)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := InitDB(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(CloseDB)
	var root model.User
	if err := db.Where("username = ?", model.RootUsername).First(&root).Error; err != nil {
		t.Fatal(err)
	}
	if !root.MustChangePassword {
		t.Fatal("existing default credential was not flagged")
	}
}

func TestInitDBRenamesLegacyAdministratorWithoutChangingPassword(t *testing.T) {
	path := filepath.Join(t.TempDir(), "xui.db")
	legacy, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	closeGorm(t, legacy)
	if err := legacy.AutoMigrate(&model.User{}); err != nil {
		t.Fatal(err)
	}
	old := model.User{Username: "old-manager", Password: "existing-hash"}
	if err := legacy.Create(&old).Error; err != nil {
		t.Fatal(err)
	}
	if err := InitDB(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(CloseDB)
	var admin model.User
	if err := db.Where("username = ?", model.AdminUsername).First(&admin).Error; err != nil {
		t.Fatal(err)
	}
	if admin.Id != old.Id || admin.Password != old.Password {
		t.Fatalf("升级应保留原管理员 ID 和密码：got=%+v old=%+v", admin, old)
	}
}

// 老库升级：monthly_reset 是后加的列，升级时必须回填为“按月计算”，
// 否则老客户会静默丢掉月度清零，流量一路累计到上限后永久停用。
func TestInitInboundBackfillsMonthlyReset(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "xui.db")

	// 造一个升级前的老库（表里没有 monthly_reset 列）。
	legacy, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	closeGorm(t, legacy)
	if err = legacy.Exec(`CREATE TABLE inbounds (
		id integer PRIMARY KEY AUTOINCREMENT,
		user_id integer,
		up integer,
		down integer,
		total integer,
		remark text,
		enable numeric,
		expiry_time integer,
		listen text,
		port integer UNIQUE,
		protocol text,
		settings text,
		stream_settings text,
		tag text UNIQUE,
		sniffing text)`).Error; err != nil {
		t.Fatal(err)
	}
	if err = legacy.Exec(`INSERT INTO inbounds (user_id, up, down, total, remark, enable, expiry_time, port, protocol, tag) VALUES
		(1, 512, 1024, 1048576, '老客户', 1, 0, 8080, 'vless', 'inbound-8080'),
		(1, 0, 0, 0, '老客户无限制', 1, 0, 8081, 'vless', 'inbound-8081')`).Error; err != nil {
		t.Fatal(err)
	}
	if sqlDB, e := legacy.DB(); e == nil {
		defer sqlDB.Close()
	}

	// 走真实初始化流程。
	if err = InitDB(dbPath); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(CloseDB)
	var rows []model.Inbound
	if err = db.Order("port").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("老数据丢失: %+v", rows)
	}
	for _, in := range rows {
		if !in.MonthlyReset {
			t.Errorf("端口 %d 未回填为按月计算: %+v", in.Port, in)
		}
	}
	// 迁移只能加列，既有数据不能被动过。
	if rows[0].Up != 512 || rows[0].Down != 1024 || rows[0].Remark != "老客户" || !rows[0].Enable {
		t.Errorf("迁移改动了既有数据: %+v", rows[0])
	}

	// 重复初始化不能把管理员手动取消的勾选又刷回 true。
	if err = db.Model(&model.Inbound{}).Where("port = ?", 8080).Update("monthly_reset", false).Error; err != nil {
		t.Fatal(err)
	}
	if err = InitDB(dbPath); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(CloseDB)
	var again model.Inbound
	if err = db.Where("port = ?", 8080).First(&again).Error; err != nil {
		t.Fatal(err)
	}
	if again.MonthlyReset {
		t.Error("重复初始化把已取消的按月计费又打开了")
	}
	// 同一轮里另一个账号的勾选不受影响。
	var other model.Inbound
	if err = db.Where("port = ?", 8081).First(&other).Error; err != nil {
		t.Fatal(err)
	}
	if !other.MonthlyReset {
		t.Errorf("端口 8081 的按月标记被误改: %+v", other)
	}
}

// 全新安装：表还不存在时不该触发回填，新建的入站默认是累计计费（不按月清零）。
func TestInitInboundFreshInstallDefaultsToCumulative(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "xui.db")
	if err := InitDB(dbPath); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(CloseDB)
	if err := db.Create(&model.Inbound{Port: 9090, Total: 1024, Tag: "inbound-9090"}).Error; err != nil {
		t.Fatal(err)
	}
	var in model.Inbound
	if err := db.Where("port = ?", 9090).First(&in).Error; err != nil {
		t.Fatal(err)
	}
	if in.MonthlyReset {
		t.Errorf("新建入站默认不应按月计费（勾选后才按月清零）: %+v", in)
	}
}

func TestDuplicateSettingMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "migration.db")
	old, e := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if e != nil {
		t.Fatal(e)
	}
	closeGorm(t, old)
	for _, stmt := range []string{"CREATE TABLE settings (id integer primary key autoincrement,key text,value text)", "INSERT INTO settings(key,value) VALUES ('secret','first'),('secret','second')"} {
		if e := old.Exec(stmt).Error; e != nil {
			t.Fatal(e)
		}
	}
	if e := InitDB(path); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(CloseDB)
	var row model.Setting
	if e := db.First(&row, "key = ?", "secret").Error; e != nil || row.Value != "first" {
		t.Fatal(row, e)
	}
	var backup string
	if e := db.Raw("SELECT value FROM settings_duplicate_backup WHERE key='secret'").Scan(&backup).Error; e != nil || backup != "second" {
		t.Fatal(backup, e)
	}
	if db.Create(&model.Setting{Key: "secret"}).Error == nil {
		t.Fatal("missing unique constraint")
	}
}
