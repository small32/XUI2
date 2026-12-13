class User {

    constructor() {
        this.username = "";
        this.password = "";
    }
}

class Msg {

    constructor(success, msg, obj) {
        this.success = false;
        this.msg = "";
        this.obj = null;

        if (success != null) {
            this.success = success;
        }
        if (msg != null) {
            this.msg = msg;
        }
        if (obj != null) {
            this.obj = obj;
        }
    }
}

class DBInbound {

    constructor(data) {
        this.id = 0;
        this.userId = 0;
        this.up = 0;
        this.down = 0;
        this.total = 0;
        this.remark = "";
        this.enable = true;
        this.expiryTime = 0;
        // 按月计算：勾选后每月 1 日清零重新计流量；不勾选则累计使用、流量用完即止。
        this.monthlyReset = false;
        this.targetNodes = '';
        this.nodeConfigs = '';
        this.sharedPassword = '';

        this.remoteAddress = "";
        this.listen = "";
        this.port = 0;
        this.protocol = "";
        this.settings = "";
        this.streamSettings = "";
        this.tag = "";
        this.sniffing = "";

        if (data == null) {
            return;
        }
        ObjectUtil.cloneProps(this, data);
    }

    get totalGB() {
        return toFixed(this.total / ONE_GB, 2);
    }

    set totalGB(gb) {
        this.total = toFixed(gb * ONE_GB, 0);
    }

    get isVMess() {
        return this.protocol === Protocols.VMESS;
    }

    get isVLess() {
        return this.protocol === Protocols.VLESS;
    }

    get isTrojan() {
        return this.protocol === Protocols.TROJAN;
    }

    get isSS() {
        return this.protocol === Protocols.SHADOWSOCKS;
    }

    get isSocks() {
        return this.protocol === Protocols.SOCKS;
    }

    get isHTTP() {
        return this.protocol === Protocols.HTTP;
    }

    get address() {
        if (!ObjectUtil.isEmpty(this.remoteAddress)) return this.remoteAddress;
        let address = location.hostname;
        if (!ObjectUtil.isEmpty(this.listen) && this.listen !== "0.0.0.0") {
            address = this.listen;
        }
        return address;
    }

    get _expiryTime() {
        if (this.expiryTime === 0) {
            return null;
        }
        return moment(this.expiryTime);
    }

    set _expiryTime(t) {
        if (t == null) {
            this.expiryTime = 0;
        } else {
            // 到期按日计：界面只选日期，保存为该日 23:59:59 截止
            this.expiryTime = moment(t).endOf('day').valueOf();
        }
    }

    get isExpiry() {
        return this.expiryTime < new Date().getTime();
    }

    // streamView 从 streamSettings 解析出“传输配置”列需要的摘要项。
    // 解析结果缓存一次，避免列模板每次渲染都重复 JSON.parse。
    get streamView() {
        if (this._streamView === undefined) {
            let view = { network: 'tcp', isTls: false, isXTls: false };
            if (!ObjectUtil.isEmpty(this.streamSettings)) {
                try {
                    const s = JSON.parse(this.streamSettings);
                    view = {
                        network: s.network || 'tcp',
                        isTls: s.security === 'tls',
                        isXTls: s.security === 'xtls',
                    };
                } catch (e) {
                    view = { network: 'tcp', isTls: false, isXTls: false };
                }
            }
            this._streamView = view;
        }
        return this._streamView;
    }

    toInbound() {
        let settings = {};
        if (!ObjectUtil.isEmpty(this.settings)) {
            settings = JSON.parse(this.settings);
        }

        let streamSettings = {};
        if (!ObjectUtil.isEmpty(this.streamSettings)) {
            streamSettings = JSON.parse(this.streamSettings);
        }

        let sniffing = {};
        if (!ObjectUtil.isEmpty(this.sniffing)) {
            sniffing = JSON.parse(this.sniffing);
        }
        const config = {
            port: this.port,
            listen: this.listen,
            protocol: this.protocol,
            settings: settings,
            streamSettings: streamSettings,
            tag: this.tag,
            sniffing: sniffing,
        };
        return Inbound.fromJson(config);
    }

    hasLink() {
        if(this.nodeConfigs){
            let configs;
            try { configs=JSON.parse(this.nodeConfigs); } catch (_) { configs=null; }
            if(configs && Object.values(configs).some(c=>c && [Protocols.VMESS,Protocols.VLESS,Protocols.TROJAN,Protocols.SHADOWSOCKS,Protocols.SOCKS,Protocols.HTTP].includes(c.protocol)))return true;}
        switch (this.protocol) {
            case Protocols.VMESS:
            case Protocols.VLESS:
            case Protocols.TROJAN:
            case Protocols.SHADOWSOCKS:
            case Protocols.SOCKS:
            case Protocols.HTTP:
                return true;
            default:
                return false;
        }
    }

    genLink(address=this.address, remark=this.remark) {
        const inbound = this.toInbound();
        return inbound.genLink(address, remark);
    }
}

class AllSetting {

    constructor(data) {
        this.serverName = "主服务器";
        this.webListen = "";
        this.webPort = 54321;
        this.webCertFile = "";
        this.webKeyFile = "";
        this.webBasePath = "/";
        this.xrayTemplateConfig = "";
        this.xrayPlan = "";
		this.localProxyEnable = false;
        this.restrictedLoginEnable = false;
        this.localSettingEnable = false;
        this.externalHost = "";

        this.timeLocation = "Asia/Shanghai";

        if (data == null) {
            return
        }
        ObjectUtil.cloneProps(this, data);
    }

    equals(other) {
        return ObjectUtil.equals(this, other);
    }
}
