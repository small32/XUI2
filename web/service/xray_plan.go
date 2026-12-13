package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
	"xui/config"
	"xui/database"
	"xui/util/common"
	"xui/web/entity"
	"xui/xray"
)

var planMu sync.Mutex

const stateKey = "xraySwitchState"

type templateTask struct {
	Time    string
	Days    []int
	Target  int
	Enabled bool
	Monthly bool `json:"Monthly,omitempty"`
}
type templatePlan struct {
	Names   []string
	Second  string
	Enabled bool
	Tasks   []templateTask
}

func (p templatePlan) config(s *entity.AllSetting, id int) string {
	if id == 2 {
		return p.Second
	}
	return s.XrayTemplateConfig
}
func parsePlan(s *entity.AllSetting) (templatePlan, error) {
	p := templatePlan{Names: []string{"配置一", "配置二"}, Second: s.XrayTemplateConfig}
	if s.XrayPlan == "" {
		return p, nil
	}
	if !strings.HasPrefix(strings.TrimSpace(s.XrayPlan), "{") {
		return p, errors.New("模板计划格式无效")
	}
	if err := json.Unmarshal([]byte(s.XrayPlan), &p); err != nil {
		return p, err
	}
	if len(p.Names) != 2 || strings.TrimSpace(p.Names[0]) == "" || strings.TrimSpace(p.Names[1]) == "" || strings.TrimSpace(p.Names[0]) == strings.TrimSpace(p.Names[1]) {
		return p, errors.New("请填写两个不同的模板名称")
	}
	if _, err := xray.BuildLocalProxyTemplate(p.Second, s.LocalProxyEnable); err != nil {
		return p, fmt.Errorf("模板二配置错误: %w", err)
	}
	if err := json.Unmarshal([]byte(p.Second), new(xray.Config)); err != nil {
		return p, err
	}
	// Each day of the month can eventually coincide with any weekday.
	type occupied struct {
		monthly bool
		days    map[int]bool
	}
	seen := map[string]occupied{}
	for _, task := range p.Tasks {
		t, err := time.Parse("15:04", task.Time)
		if err != nil || t.Format("15:04") != task.Time || len(task.Days) == 0 || task.Target < 1 || task.Target > 2 {
			return p, errors.New("任务需要有效的时间、重复周期和目标模板")
		}
		slot, exists := seen[task.Time]
		if !exists {
			slot = occupied{task.Monthly, map[int]bool{}}
		}
		for _, d := range task.Days {
			if task.Monthly {
				if d < 1 || d > 31 {
					return p, errors.New("每月日期必须在 1 至 31 日之间")
				}
			} else if d < 0 || d > 6 {
				return p, errors.New("星期无效")
			}
			if !task.Enabled {
				continue
			}
			if slot.monthly != task.Monthly || slot.days[d] {
				return p, fmt.Errorf("%s 存在重叠的执行日期", task.Time)
			}
			slot.days[d] = true
			seen[task.Time] = slot
		}
	}
	return p, nil
}

type occurrence struct {
	At     int64
	Target int
}

// Walk actual calendar dates so a missing 31st never rolls into the next month.
// Two successive occurrences of the 31st can be 61 days apart.
func (p templatePlan) window(now time.Time) (prev, next occurrence) {
	if !p.Enabled {
		return
	}
	now = now.In(common.ShanghaiLocation)
	for _, task := range p.Tasks {
		if !task.Enabled {
			continue
		}
		span := 7
		if task.Monthly {
			span = 62
		}
		clock, _ := time.Parse("15:04", task.Time)
		base := time.Date(now.Year(), now.Month(), now.Day(), clock.Hour(), clock.Minute(), 0, 0, now.Location())
		var days [32]bool
		for _, d := range task.Days {
			days[d] = true
		}
		for i := -span; i <= span; i++ {
			date := base.AddDate(0, 0, i)
			day := int(date.Weekday())
			if task.Monthly {
				day = date.Day()
			}
			if !days[day] {
				continue
			}
			at := date.Unix()
			if at <= now.Unix() {
				if at > prev.At {
					prev = occurrence{at, task.Target}
				}
			} else {
				if next.At == 0 || at < next.At {
					next = occurrence{at, task.Target}
				}
				break
			}
		}
	}
	return
}

type switchLog struct {
	At                       int64
	Source, From, To, Result string
	Failed                   bool
}
type switchState struct {
	Active int
	Last   int64
	Manual bool
	Logs   []switchLog
}

func readSwitchState() (switchState, error) {
	st := switchState{Active: 1}
	row, err := new(SettingService).getSetting(stateKey)
	if database.IsNotFound(err) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	err = json.Unmarshal([]byte(row.Value), &st)
	if st.Active != 1 && st.Active != 2 {
		return st, errors.New("模板编号无效")
	}
	return st, err
}
func (s *XrayService) TemplateStatus() (interface{}, error) {
	planMu.Lock()
	defer planMu.Unlock()
	cfg, err := s.settingService.GetAllSetting()
	if err != nil {
		return nil, err
	}
	plan, err := parsePlan(cfg)
	if err != nil {
		return nil, err
	}
	st, err := readSwitchState()
	if err != nil {
		return nil, err
	}
	_, next := plan.window(time.Now())
	running := s.IsXrayRunning()
	pending := false
	if running {
		desired, e := s.buildTemplate(plan.config(cfg, st.Active), cfg.LocalProxyEnable)
		lock.RLock()
		pending = e != nil || !isXrayRunningLocked() || !p.GetConfig().Equals(desired)
		lock.RUnlock()
	}
	if plan.Tasks == nil {
		plan.Tasks = []templateTask{}
	}
	return map[string]interface{}{
		"active": st.Active, "running": running, "pending": pending,
		"next": next, "logs": st.Logs, "names": plan.Names,
		"enabled": plan.Enabled, "tasks": plan.Tasks,
	}, nil
}
func checkTemplate(c *xray.Config) error {
	f, err := os.CreateTemp("bin", "template-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(c)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, xray.GetBinaryPath(), "run", "-test", "-c", f.Name()).CombinedOutput()
	if err != nil {
		return fmt.Errorf("Xray 配置检查失败 %v %.800s", err, out)
	}
	return nil
}
func (s *XrayService) CheckTemplate(raw string, proxy bool) error {
	cfg, err := s.buildTemplate(raw, proxy)
	if err != nil {
		return err
	}
	return checkTemplate(cfg)
}
func stopForTemplateLocked() error {
	if isXrayRunningLocked() {
		if err := p.Stop(); err != nil {
			return err
		}
		for i := 0; i < 100 && p.IsRunning(); i++ {
			time.Sleep(20 * time.Millisecond)
		}
		if p.IsRunning() {
			return errors.New("原 Xray 进程未退出")
		}
	}
	return nil
}
func startTemplateLocked(c *xray.Config) error {
	if err := stopForTemplateLocked(); err != nil {
		return err
	}
	p = xray.NewProcess(c)
	processGeneration++
	result = ""
	if err := p.Start(); err != nil {
		return err
	}
	time.Sleep(time.Second)
	if !p.IsRunning() {
		return fmt.Errorf("Xray 启动后退出 %v", p.GetErr())
	}
	return nil
}

// A zero target reconciles the schedule. A manual choice consumes the most
// recent occurrence so it remains effective until the next scheduled time.
func (s *XrayService) SwitchTemplate(target int, startup bool, collect func()) error {
	planMu.Lock()
	defer planMu.Unlock()
	settings, err := s.settingService.GetAllSetting()
	if err != nil {
		return err
	}
	plan, err := parsePlan(settings)
	if err != nil {
		return err
	}
	st, err := readSwitchState()
	if err != nil {
		return err
	}
	now := time.Now()
	prev, _ := plan.window(now)
	source := "手动"
	if target == 0 {
		if prev.At == 0 || (!startup && prev.At <= st.Last) {
			return nil
		}
		if startup && st.Manual && prev.At == st.Last {
			return nil
		}
		target = prev.Target
		source = "计划"
		if startup {
			source = "启动恢复"
		}
	} else if target != 1 && target != 2 {
		return errors.New("模板编号无效")
	}
	wasManual, last := st.Manual, st.Last
	st.Manual = source == "手动" && prev.At != 0
	st.Last = prev.At
	old := st.Active
	entry := switchLog{now.Unix(), source, plan.Names[old-1], plan.Names[target-1], "成功", false}
	var rollback func() error
	locked := false
	defer func() {
		if locked {
			lock.Unlock()
		}
	}()
	apply := func() error {
		if !startup && s.IsXrayRunning() {
			lock.RLock()
			proxyRunning := false
			for _, in := range p.GetConfig().InboundConfigs {
				if in.Tag == xray.LocalHTTPTag {
					proxyRunning = true
					break
				}
			}
			lock.RUnlock()
			if proxyRunning != settings.LocalProxyEnable {
				return errors.New("本机代理开关已修改，请先重启面板")
			}
		}
		if config.Role() == "manager" && !settings.LocalProxyEnable {
			entry.Result = "已选择，本机代理关闭"
			return nil
		}
		cfg, err := s.buildTemplate(plan.config(settings, target), settings.LocalProxyEnable)
		if err != nil {
			return err
		}
		if err = checkTemplate(cfg); err != nil {
			return err
		}
		if startup {
			previous, e := s.buildTemplate(plan.config(settings, old), settings.LocalProxyEnable)
			if e != nil {
				return e
			}
			lock.Lock()
			locked = true
			start := func(c *xray.Config) error {
				if e := startTemplateLocked(c); e != nil {
					return e
				}
				return ApplySystemProxy(settings.LocalProxyEnable)
			}
			if old != target {
				rollback = func() error { return start(previous) }
			}
			return start(cfg)
		}
		lock.RLock()
		same := isXrayRunningLocked() && p.GetConfig().Equals(cfg)
		lock.RUnlock()
		if same {
			entry.Result = "配置相同，无需重启"
			return nil
		}
		if collect != nil && config.Role() == "agent" {
			collect()
		}
		lock.Lock()
		locked = true
		if !isXrayRunningLocked() {
			return errors.New("Xray 未运行，请先重启面板")
		}
		previous := p.GetConfig()

		start := func(c *xray.Config) error {
			if err := startTemplateLocked(c); err != nil {
				return err
			}
			if settings.LocalProxyEnable {
				return waitLocalProxy()
			}
			return nil
		}
		rollback = func() error { return start(previous) }
		return start(cfg)
	}
	// Hold the process lock through state persistence to serialize normal reloads.
	err = apply()

	if err == nil {
		st.Active = target
	} else {
		if source == "手动" {
			st.Manual, st.Last = wasManual, last
		}
		entry.Failed = true
		entry.Result = err.Error()
		if rollback != nil {
			if e := rollback(); e != nil {
				err = fmt.Errorf("%v，回退失败 %v", err, e)
			} else {
				err = fmt.Errorf("%v，已回退", err)
			}
			entry.Result = err.Error()
		}
	}
	st.Logs = append([]switchLog{entry}, st.Logs...)
	if len(st.Logs) > 100 {
		st.Logs = st.Logs[:100]
	}
	raw, _ := json.Marshal(st)
	if e := s.settingService.saveSetting(stateKey, string(raw)); e != nil {
		if err == nil && rollback != nil {
			if restore := rollback(); restore != nil {
				return fmt.Errorf("保存失败 %v，回退失败 %v", e, restore)
			}
		}
		return e
	}
	return err
}
