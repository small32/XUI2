package service

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"xui/database"
	"xui/database/model"
	"xui/util/common"
	"xui/xray"

	"gorm.io/gorm"
)

type InboundService struct {
}

func (s *InboundService) GetInbounds(userId int) ([]*model.Inbound, error) {
	db := database.GetDB()
	var inbounds []*model.Inbound
	err := db.Model(model.Inbound{}).Where("user_id = ?", userId).Find(&inbounds).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return nil, err
	}
	return inbounds, nil
}

func (s *InboundService) GetAllInbounds() ([]*model.Inbound, error) {
	db := database.GetDB()
	var inbounds []*model.Inbound
	err := db.Model(model.Inbound{}).Find(&inbounds).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return nil, err
	}
	return inbounds, nil
}

func (s *InboundService) checkPortExist(port int, ignoreId int) (bool, error) {
	db := database.GetDB()
	db = db.Model(model.Inbound{}).Where("port = ?", port)
	if ignoreId > 0 {
		db = db.Where("id != ?", ignoreId)
	}
	var count int64
	err := db.Count(&count).Error
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// reservedRemarks 入站用户名禁用词：面板与系统里常见的默认管理员名，
// 受限账号（凭入站用户名+入站密码登录）用它们容易冒充管理员身份。
var reservedRemarks = map[string]bool{
	"root":  true,
	"admin": true,
}

// CheckInboundRemark 校验入站用户名（remark）是否可用：不得与面板管理员账号重名，
// 也不得使用 root / admin 这类保留名（不区分大小写）。
// 备注保留现有命名校验；受限登录使用端口号匹配入站，
// 重名会让受限账号顶着管理员用户名登录，因此禁止使用。
func (s *InboundService) CheckInboundRemark(remark string) error {
	remark = strings.TrimSpace(remark)
	if remark == "" {
		return nil
	}
	if reservedRemarks[strings.ToLower(remark)] {
		return common.NewErrorf("非法的用户名")
	}
	var count int64
	if err := database.GetDB().Model(model.User{}).Where("username = ?", remark).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return common.NewErrorf("非法的用户名")
	}
	return nil
}

func (s *InboundService) AddInbound(inbound *model.Inbound) error {
	if err := ValidateInboundPayload(inbound); err != nil {
		return err
	}
	if err := validateInboundPasswords(inbound, nil); err != nil {
		return err
	}
	exist, err := s.checkPortExist(inbound.Port, 0)
	if err != nil {
		return err
	}
	if exist {
		return common.NewError("端口已存在:", inbound.Port)
	}
	db := database.GetDB()
	return db.Save(inbound).Error
}

func (s *InboundService) AddInbounds(inbounds []*model.Inbound) (err error) {
	for _, inbound := range inbounds {
		if err := ValidateInboundPayload(inbound); err != nil {
			return err
		}
		if err := validateInboundPasswords(inbound, nil); err != nil {
			return err
		}
		exist, err := s.checkPortExist(inbound.Port, 0)
		if err != nil {
			return err
		}
		if exist {
			return common.NewError("端口已存在:", inbound.Port)
		}
	}

	db := database.GetDB()
	tx := db.Begin()
	if tx.Error != nil {
		return tx.Error
	}
	// 具名返回：defer 里才能把提交失败带回给调用方，
	// 否则迁移脚本会打印成功但一行都没落库。
	defer func() {
		if err != nil {
			tx.Rollback()
			return
		}
		err = tx.Commit().Error
	}()

	for _, inbound := range inbounds {
		err = tx.Save(inbound).Error
		if err != nil {
			return err
		}
	}

	return nil
}

func (s *InboundService) DelInbound(id int) error {
	db := database.GetDB()
	return db.Delete(model.Inbound{}, id).Error
}

func (s *InboundService) GetInbound(id int) (*model.Inbound, error) {
	db := database.GetDB()
	inbound := &model.Inbound{}
	err := db.Model(model.Inbound{}).First(inbound, id).Error
	if err != nil {
		return nil, err
	}
	return inbound, nil
}

// GetInboundByPort 按端口号取入站
func (s *InboundService) GetInboundByPort(port int) (*model.Inbound, error) {
	db := database.GetDB()
	inbound := &model.Inbound{}
	err := db.Model(model.Inbound{}).Where("port = ?", port).First(inbound).Error
	if err != nil {
		return nil, err
	}
	return inbound, nil
}

// ValidateInboundPayload 校验会原样写进 xray 配置的字段。
// settings / streamSettings / sniffing 是裸 JSON 拼进 config.json 的，非法内容会让
// 整份配置无法解析，该被控端的所有入站一起起不来；listen 是手工加引号拼的，
// 出现引号或反斜杠会破坏 JSON 结构。
func NormalizeStream(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return "{}"
	}
	return raw
}

func ValidateInboundPayload(in *model.Inbound) error {
	in.StreamSettings = NormalizeStream(in.StreamSettings)
	for _, field := range []struct {
		name string
		raw  string
	}{
		{"settings", in.Settings},
		{"streamSettings", in.StreamSettings},
		{"sniffing", in.Sniffing},
	} {
		if strings.TrimSpace(field.raw) == "" {
			continue
		}
		if !json.Valid([]byte(field.raw)) {
			return common.NewErrorf("%s 不是合法的 JSON", field.name)
		}
	}
	if strings.ContainsAny(in.Listen, "\"\\\r\n") {
		return common.NewError("监听地址包含非法字符")
	}
	return nil
}

// CheckInboundCredential 校验受限登录凭据：账号=入站端口号，密码=入站密码或统一密码。
func (s *InboundService) CheckInboundCredential(username, password string) *model.Inbound {
	port, err := strconv.Atoi(username)
	if err != nil || port < 1 || port > 65535 || password == "" {
		return nil
	}
	var inbound model.Inbound
	if err := database.GetDB().Where("port = ?", port).First(&inbound).Error; err != nil || inbound.Id == 0 {
		return nil
	}
	expected := inboundPassword(&inbound)
	if expected == "" || subtle.ConstantTimeCompare([]byte(expected), []byte(password)) != 1 {
		return nil
	}
	return &inbound
}

// GetInboundPassword 按入站 id 取其当前密码，用于受限登录会话内脱敏回显。
// 受限请求不依赖客户端会话中的密码快照（方案避免把入站密码写进 Cookie）。
func (s *InboundService) GetInboundPassword(id int) (string, bool) {
	inbound, err := s.GetInbound(id)
	if err != nil || inbound == nil {
		return "", false
	}
	password := inboundPassword(inbound)
	if password == "" {
		return "", false
	}
	return password, true
}

// inboundPassword 按协议从入站 settings 中取"密码"，口径与面板详细信息弹窗一致
func inboundPassword(inbound *model.Inbound) string {
	if inbound.SharedPassword != "" {
		return inbound.SharedPassword
	}
	var settings map[string]interface{}
	if err := json.Unmarshal([]byte(inbound.Settings), &settings); err != nil {
		return ""
	}
	switch inbound.Protocol {
	case model.Trojan:
		// settings.clients[0].password
		return arrayFieldPassword(settings["clients"], "password")
	case model.Shadowsocks:
		if v, ok := settings["password"].(string); ok {
			return v
		}
	case model.Socks, model.Http:
		// settings.accounts[0].pass
		return arrayFieldPassword(settings["accounts"], "pass")
	}
	return ""
}

// arrayFieldPassword 取数组首个元素的指定字符串字段
func arrayFieldPassword(raw interface{}, field string) string {
	arr, ok := raw.([]interface{})
	if !ok || len(arr) == 0 {
		return ""
	}
	obj, ok := arr[0].(map[string]interface{})
	if !ok {
		return ""
	}
	if v, ok := obj[field].(string); ok {
		return v
	}
	return ""
}

func (s *InboundService) UpdateInbound(inbound *model.Inbound) error {
	if err := ValidateInboundPayload(inbound); err != nil {
		return err
	}
	exist, err := s.checkPortExist(inbound.Port, inbound.Id)
	if err != nil {
		return err
	}
	if exist {
		return common.NewError("端口已存在:", inbound.Port)
	}

	db := database.GetDB()
	return db.Transaction(func(tx *gorm.DB) error {
		oldInbound := &model.Inbound{}
		if err := tx.Where("id = ?", inbound.Id).First(oldInbound).Error; err != nil {
			return err
		}
		if err := validateInboundPasswords(inbound, oldInbound); err != nil {
			return err
		}
		disabledBy := oldInbound.DisabledBy
		if inbound.Enable {
			disabledBy = ""
		} else if inbound.DisabledBy != "" {
			disabledBy = inbound.DisabledBy
		} else if oldInbound.Enable && disabledBy == "" {
			disabledBy = "manual"
		}
		// Update only editable columns. AddTraffic increments up/down in SQL, so
		// an edit racing with a traffic sample cannot write stale counters back.
		updates := map[string]interface{}{
			"target_nodes": inbound.TargetNodes,
			"node_configs": inbound.NodeConfigs, "shared_password": inbound.SharedPassword,
			"total": inbound.Total, "remark": inbound.Remark, "enable": inbound.Enable,
			"disabled_by": disabledBy, "expiry_time": inbound.ExpiryTime,
			"monthly_reset": inbound.MonthlyReset, "listen": inbound.Listen,
			"port": inbound.Port, "protocol": inbound.Protocol, "settings": inbound.Settings,
			"stream_settings": inbound.StreamSettings, "sniffing": inbound.Sniffing,
			"tag":              fmt.Sprintf("inbound-%v", inbound.Port),
			"manager_revision": inbound.ManagerRevision,
		}
		result := tx.Model(&model.Inbound{}).Where("id = ?", inbound.Id).Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("入站不存在或已被删除")
		}
		return nil
	})
}

// ResetTraffic 将指定入站的 up/down 清零，用于"重置流量"。
// 独立于 UpdateInbound：编辑入站时不应覆盖已累加的流量，
// 而重置是一个显式清零动作，走独立的写库路径。
func (s *InboundService) ResetTraffic(id int) error {
	agentMonthlyMu.Lock()
	defer agentMonthlyMu.Unlock()
	return database.GetDB().Model(&model.Inbound{}).
		Where("id = ?", id).
		UpdateColumns(map[string]interface{}{"up": 0, "down": 0}).
		Error
}

func (s *InboundService) AddTraffic(traffics []*xray.Traffic) (err error) {
	if len(traffics) == 0 {
		return nil
	}
	// Serialize sampling with agent monthly snapshots and explicit resets.
	// Otherwise an increment between the snapshot read and zeroing disappears.
	agentMonthlyMu.Lock()
	defer agentMonthlyMu.Unlock()
	db := database.GetDB()
	db = db.Model(model.Inbound{})
	tx := db.Begin()
	if tx.Error != nil {
		return tx.Error
	}
	defer func() {
		if err != nil {
			tx.Rollback()
		} else {
			// The caller advances Xray's sampling baseline only when this
			// function returns nil, so a failed commit must be reported too.
			err = tx.Commit().Error
		}
	}()
	for _, traffic := range traffics {
		if traffic.IsInbound {
			err = tx.Where("tag = ?", traffic.Tag).
				UpdateColumn("up", gorm.Expr("up + ?", traffic.Up)).
				UpdateColumn("down", gorm.Expr("down + ?", traffic.Down)).
				Error
			if err != nil {
				return
			}
		}
	}
	return
}

// expiredAt 判断入站是否已过到期时间（毫秒时间戳，0 表示无限期）。
func expiredAt(in *model.Inbound, nowMs int64) bool {
	return in.ExpiryTime > 0 && in.ExpiryTime <= nowMs
}

// DisableInvalidInbounds only enforces expiration on an agent. Shared traffic
// limits belong to the manager, which has usage from all agents.
func (s *InboundService) DisableInvalidInbounds() (int64, error) {
	db := database.GetDB()
	var enabled []model.Inbound
	if err := db.Where("enable = ?", true).Find(&enabled).Error; err != nil {
		return 0, err
	}
	ids := make([]int, 0)
	now := time.Now().UnixMilli()
	for i := range enabled {
		if expiredAt(&enabled[i], now) {
			ids = append(ids, enabled[i].Id)
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	err := db.Model(&model.Inbound{}).Where("id IN ?", ids).Updates(map[string]interface{}{"enable": false, "disabled_by": "expired"}).Error
	return int64(len(ids)), err
}
