package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"xui/util/common"
	"xui/web/entity"
)

func TestTemplateWeeklyWindow(t *testing.T) {
	p := templatePlan{Enabled: true, Tasks: []templateTask{{"08:00", []int{1}, 1, true}, {"18:00", []int{5}, 2, true}, {"12:00", []int{0}, 1, false}}}
	monday := time.Date(2026, 12, 14, 8, 0, 0, 0, common.ShanghaiLocation)
	prev, next := p.window(monday.UTC().Add(-time.Second))
	if prev.Target != 2 || next.At != monday.Unix() {
		t.Fatal(prev, next)
	}
	prev, next = p.window(monday.UTC())
	if prev.Target != 1 || next.Target != 2 || next.At != monday.Add(106*time.Hour).Unix() {
		t.Fatal(prev, next)
	}
	p.Tasks = p.Tasks[:1]
	prev, next = p.window(monday)
	if prev.At != monday.Unix() || next.At != monday.Add(168*time.Hour).Unix() {
		t.Fatal(prev, next)
	}
}
func TestTemplateConflict(t *testing.T) {
	for _, raw := range []string{
		`{"Tasks":[{"Time":"08:00","Days":[1,3],"Target":1,"Enabled":true},{"Time":"08:00","Days":[3],"Target":2,"Enabled":true}]}`,
		`{"Tasks":[{"Time":"24:00","Days":[1],"Target":1}]}`, `{"Second":"null"}`, `{"Names":["a","a"]}`,
	} {
		if _, err := parsePlan(&entity.AllSetting{XrayPlan: raw, XrayTemplateConfig: "{}"}); err == nil {
			t.Fatal(raw)
		}
	}
}
func TestTemplateSelectionAndRecovery(t *testing.T) {
	clientTestDB(t)
	ss := new(SettingService)
	settings, err := ss.GetAllSetting()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := parsePlan(settings)
	if err != nil || plan.Second != settings.XrayTemplateConfig || plan.Enabled {
		t.Fatal(err)
	}
	plan.Second = manualProxyTemplate
	plan.Enabled = true
	plan.Tasks = []templateTask{{"00:00", []int{0, 1, 2, 3, 4, 5, 6}, 2, true}}
	data, _ := json.Marshal(plan)
	settings.XrayPlan = string(data)
	if err = ss.UpdateAllSetting(settings); err != nil {
		t.Fatal(err)
	}
	svc := new(XrayService)
	for _, step := range []struct {
		target int
		boot   bool
		want   int
		logs   int
	}{{0, false, 1, 0}, {0, true, 2, 1}, {1, false, 1, 2}, {0, true, 1, 2}, {0, false, 1, 2}, {2, false, 2, 3}} {
		if err = svc.SwitchTemplate(step.target, step.boot, nil); err != nil {
			t.Fatal(err)
		}
		state, e := readSwitchState()
		if e != nil || state.Active != step.want || len(state.Logs) != step.logs {
			t.Fatal(state, e)
		}
		selected, e := ss.GetXrayConfigTemplate()
		if e != nil || selected != plan.config(settings, step.want) {
			t.Fatalf("wrong active template %d: %v", step.want, e)
		}
		cfg, e := svc.GetXrayConfig()
		if e != nil || strings.Contains(string(cfg.OutboundConfigs), "to-b") != (step.want == 2) {
			t.Fatal(cfg, e)
		}
	}
	t.Setenv("XUI_ROLE", "agent")
	// No Xray executable in the isolated service working directory.
	t.Chdir(t.TempDir())
	if err = svc.SwitchTemplate(1, false, nil); err == nil {
		t.Fatal("missing core accepted")
	}
	st, err := readSwitchState()
	if err != nil || st.Active != 2 || !st.Logs[0].Failed {
		t.Fatal(st, err)
	}
}

func TestTemplateSettingsAtomicAndReset(t *testing.T) {
	clientTestDB(t)
	ss := new(SettingService)
	settings, err := ss.GetAllSetting()
	if err != nil {
		t.Fatal(err)
	}
	original := settings.XrayTemplateConfig
	settings.XrayTemplateConfig = "{}"
	settings.XrayPlan = `{"Second":"[]"}`
	if ss.UpdateAllSetting(settings) == nil {
		t.Fatal("bad secondary accepted")
	}
	saved, err := ss.GetAllSetting()
	if err != nil || saved.XrayTemplateConfig != original {
		t.Fatal("partial save", err)
	}
	settings.XrayPlan = `{"Names":["A","B"],"Second":"{}","Tasks":[]}`
	if err := ss.UpdateAllSetting(settings); err != nil {
		t.Fatal(err)
	}
	svc := new(XrayService)
	if err := svc.SwitchTemplate(2, false, nil); err != nil {
		t.Fatal(err)
	}
	if err := ss.ResetSettings(); err != nil {
		t.Fatal(err)
	}
	st, err := readSwitchState()
	if err != nil || st.Active != 1 || len(st.Logs) != 0 {
		t.Fatal(st, err)
	}
}

func TestTemplateStatusSavedSchedule(t *testing.T) {
	clientTestDB(t)
	ss := new(SettingService)
	cfg, err := ss.GetAllSetting()
	if err != nil {
		t.Fatal(err)
	}
	cfg.XrayPlan = `{"Names":["Day","Night"],"Second":"{}","Enabled":true,"Tasks":[{"Time":"08:00","Days":[1],"Target":1,"Enabled":true},{"Time":"18:00","Days":[2],"Target":2,"Enabled":false}]}`
	if err := ss.UpdateAllSetting(cfg); err != nil {
		t.Fatal(err)
	}
	svc := new(XrayService)
	if err := svc.SwitchTemplate(2, false, nil); err != nil {
		t.Fatal(err)
	}
	status, err := svc.TemplateStatus()
	if err != nil {
		t.Fatal(err)
	}
	data := status.(map[string]interface{})
	tasks := data["tasks"].([]templateTask)
	if data["active"] != 2 || data["enabled"] != true || data["running"] != false || len(tasks) != 2 || tasks[1].Enabled || tasks[1].Target != 2 || data["next"].(occurrence).Target != 1 {
		t.Fatal(data)
	}
}
