package controller

import (
	"errors"
	"github.com/gin-gonic/gin"
	"time"
	"xui/config"
	"xui/database/model"
	"xui/web/entity"
	"xui/web/job"
	"xui/web/service"
	"xui/web/session"
)

type updateUserForm struct {
	OldUsername string `json:"oldUsername" form:"oldUsername"`
	OldPassword string `json:"oldPassword" form:"oldPassword"`
	NewUsername string `json:"newUsername" form:"newUsername"`
	NewPassword string `json:"newPassword" form:"newPassword"`
}

type SettingController struct {
	settingService service.SettingService
	userService    service.UserService
	panelService   service.PanelService
}

func NewSettingController(g *gin.RouterGroup) *SettingController {
	a := &SettingController{}
	a.initRouter(g)
	return a
}

func (a *SettingController) initRouter(g *gin.RouterGroup) {
	g = g.Group("/setting")

	g.POST("/all", a.getAllSetting)
	g.POST("/templateStatus", func(c *gin.Context) {
		status, err := new(service.XrayService).TemplateStatus()
		jsonObj(c, status, err)
	})
	g.POST("/templateCheck", func(c *gin.Context) {
		var req struct {
			Raw   string `form:"raw"`
			Proxy bool   `form:"proxy"`
		}
		err := c.ShouldBind(&req)
		if err == nil {
			err = new(service.XrayService).CheckTemplate(req.Raw, req.Proxy)
		}
		jsonMsg(c, "检查模板", err)
	})
	g.POST("/templateSwitch", func(c *gin.Context) {
		var req struct {
			Target int `form:"target" binding:"required"`
		}
		err := c.ShouldBind(&req)
		if err == nil {
			err = new(service.XrayService).SwitchTemplate(req.Target, false, job.PanelTraffic.Run)
		}
		jsonMsg(c, "切换模板", err)
	})
	g.POST("/update", a.updateSetting)
	g.POST("/updateUser", a.updateUser)
	g.POST("/restartPanel", a.restartPanel)
	g.POST("/connectionInfo", a.connectionInfo)
}

func (a *SettingController) getAllSetting(c *gin.Context) {
	allSetting, err := a.settingService.GetAllSetting()
	if err != nil {
		jsonMsg(c, "获取设置", err)
		return
	}
	jsonObj(c, allSetting, nil)
}

// connectionInfo 返回被控端(agent)对外连接信息；仅 agent 角色提供，其余角色返回空，避免泄露令牌与指纹。
func (a *SettingController) connectionInfo(c *gin.Context) {
	if config.Role() != "agent" {
		jsonObj(c, &entity.AgentConnectionInfo{}, nil)
		return
	}
	info, err := a.settingService.AgentConnectionInfo()
	jsonObj(c, info, err)
}

func (a *SettingController) updateSetting(c *gin.Context) {
	allSetting := &entity.AllSetting{}
	err := c.ShouldBind(allSetting)
	if err != nil {
		jsonMsg(c, "修改设置", err)
		return
	}
	err = a.settingService.UpdateAllSetting(allSetting)
	jsonMsg(c, "修改设置", err)
}

func (a *SettingController) updateUser(c *gin.Context) {
	form := &updateUserForm{}
	err := c.ShouldBind(form)
	if err != nil {
		jsonMsg(c, "修改用户", err)
		return
	}
	user := session.GetLoginUser(c)
	if user == nil || user.Username != model.AdminUsername {
		jsonMsg(c, "修改用户", errors.New("只有 admin 账号可在面板修改密码"))
		return
	}
	// 会话里不保存密码（安全考虑），旧密码校验必须对数据库进行，
	// 不能用会话中的 user.Password（恒为空）。
	if a.userService.CheckUser(form.OldUsername, form.OldPassword) == nil ||
		user.Username != form.OldUsername {
		jsonMsg(c, "修改用户", errors.New("原用户名或原密码错误"))
		return
	}
	if form.NewUsername != model.AdminUsername || form.NewPassword == "" {
		jsonMsg(c, "修改用户", errors.New("管理员用户名固定为 admin，新密码不能为空"))
		return
	}
	err = a.userService.UpdateUser(user.Id, form.NewUsername, form.NewPassword)
	if err == nil {
		if refreshed := a.userService.CheckUser(form.NewUsername, form.NewPassword); refreshed != nil {
			session.SetLoginUser(c, refreshed)
		}
	}
	jsonMsg(c, "修改用户", err)
}

func (a *SettingController) restartPanel(c *gin.Context) {
	err := a.panelService.RestartPanel(time.Second * 3)
	jsonMsg(c, "重启面板", err)
}
