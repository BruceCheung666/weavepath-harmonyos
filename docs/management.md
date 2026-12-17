# 托管配置与外部操作

织径使用 `pub.cld.weavepath`。测试时请用专用组织、独立账号和短期凭据。部署前请在自己的 HEM 环境验证策略下发和撤销。

## 华为企业设备管理

通过 [HEM 应用启动配置](https://developer.huawei.com/consumer/cn/doc/HEM/hem-kuaisukaitong-hemchangyongdingzhiosnext-0000002524002086/) 分发名为 `weavepath.json` 的文件。应用声明 [GET_ENTERPRISE_CONFIG](https://developer.huawei.com/consumer/cn/doc/doccenter-capabilities/permissions-for-all/)。Go 只读取系统挂载在应用沙箱内的下列位置。

1. `/data/ecust/currentUser/weavepath.json` 优先。
2. 仅当前用户文件不存在时才读取 `/data/ecust/forAll/weavepath.json`。

当前用户文件整体替代公共文件。两个文件均缺失时按个人设备运行。文件必须是至多 64 KiB 的常规 JSON 对象，字段区分大小写。不接受未知键、重复键、null、无效类型或冲突选项。配置无效时停止接入。VPN 扩展会复核策略，已运行时收到变更会结束会话，重新连接应用新策略。用户的个人网络开关保留供解除管理后使用。

一个不带凭据的示例，要求使用 Tailnet DNS 和子网，禁止外部入站连接。

```json
{
  "ManagedByOrganizationName": "示例组织",
  "ManagedByCaption": "联系网络支持",
  "ManagedByURL": "https://help.example.test/network",
  "UseTailscaleDNSSettings": "always",
  "UseTailscaleSubnets": "always",
  "AllowIncomingConnections": "never",
  "KeyExpirationNotice": "24h"
}
```

### 支持的键

详见 [Go 类型与校验](../probe/mobile/management.go)、[登录和身份校验](../probe/mobile/accounts.go)及 [ArkTS 策略视图](../entry/src/main/ets/vpn/Management.ets)。

| 字段 | 类型与用途 |
| --- | --- |
| `ManagedByOrganizationName`、`ManagedByCaption`、`ManagedByURL` | 组织、说明、可点开的 HTTPS 帮助地址。URL 不带用户信息、查询或片段 |
| `LoginURL` | 协调服务器的 HTTPS 源，可带端口，不带路径。不同源的旧账号不能沿用原密钥登录新服务器 |
| `Hostname` | 长度 1 至 63 的设备主机名，用 ASCII 字母、数字和中划线，首尾为字母或数字 |
| `Tailnet` | 交给上游策略客户端的网络选择字符串，可带 `required:` 或 `recommended:` 前缀，多个名称用逗号分隔 |
| `AuthKey`、`AuthKey.ConnectAutomatically` | 原生层读取新账号注册密钥。后者是布尔值，需同时提供密钥，允许从桌面正常启动应用时发起连接。系统 VPN 授权仍有效 |
| `ForceEnabled` | 布尔值，连接就绪后限制应用内断开。桌面卡片改为查看状态，连接通知不提供断开入口。系统仍可终止 VPN |
| `UseTailscaleDNSSettings`、`UseTailscaleSubnets`、`AllowIncomingConnections`、`ExitNodeAllowLANAccess` | `always`、`never` 或 `user-decides` |
| `ExitNodeID`、`AllowedSuggestedExitNodes` | 前者为稳定节点 ID 或 `auto:any`。后者为允许自动建议的稳定 ID 字符串数组 |
| `HiddenNetworkDevices` | 可隐藏 `current-user`、`other-users`、`tagged-devices` 类别，使用字符串数组。访问控制仍由网络策略负责 |
| `ExcludedPackageNames`、`IncludedPackageNames` | 逗号分隔的鸿蒙包名，二选一。受设备应用分流上限限制，不能包含本应用 |
| `KeyExpirationNotice` | Go 时长字符串，精确到秒。默认 `24h`，`0s` 禁用提前提醒。实际通知取决于系统授权。系统不接受后台提醒时，界面显示说明，并在连接期间检查和重试 |
| `OnboardingFlow`、`ExitNodesPicker`、`RunExitNode`、`ManageTailnetLock`、`TestMenu` | `show` 或 `hide`，控制对应界面 |
| `HardwareAttestation` | 布尔值。按身份使用系统 [HUKS](https://developer.huawei.com/consumer/cn/doc/HarmonyOS-references/js-apis-huks/) 内的 P-256 密钥签名。未对芯片证书链或 TEE 等级作鉴定 |
| `PostureChecking`、`DeviceSerialNumber` | 仅前者为 `always` 时向上游策略客户端提供后者，后者由管理员填写。未申请读取设备序列号的特权。前者也允许 `never`、`user-decides` |

注册密钥和设备序列号不进入界面的策略 JSON。密钥仍存在于组织分发的原始文件中，应限制其访问范围、有效期和复用。受管状态下不提供自助远程诊断上传。设备签名要求或主动序列号上报开启时，只有显式配置的协调源或默认官方协调源能接收相应信息。

## 连接中的策略检查

个人用户可以在连接期间应用 DNS、子网和分应用设置。受管开关继续使用组织指定的值。扩展会拒绝替换组织应用名单的请求，Go 端会另行检查 DNS 和子网偏好。应用名单不交给协调端。执行过程中锁定相互冲突的账号和出口操作。组织重新下发策略导致当前连接结束时，需按新策略重新建立会话。

## 从另一个鸿蒙应用请求操作

使用[显式本地 Want 的解析与复核](../entry/src/main/ets/vpn/External.ets)。指定 `bundleName` 为 `pub.cld.weavepath`，`abilityName` 为 `EntryAbility`，`action` 使用下表完整名称。

| 动作 | 参数 |
| --- | --- |
| `pub.cld.weavepath.action.CONNECT_VPN` | 无，使用本机已有账号和设置 |
| `pub.cld.weavepath.action.DISCONNECT_VPN` | 无，只能请求断开已就绪的连接 |
| `pub.cld.weavepath.action.USE_EXIT_NODE` | `exitNode` 为唯一、精确匹配的在线出口显示名。`allowLanAccess` 是布尔值，默认 false。省略名称或用空串请求停用出口，此时不能开启局域网访问 |

系统可能先显示跨应用打开提示。织径在前台显示操作的影响，用户确认时再次核对会话、设备、出口、策略和 60 秒时限。参数不能指定登录密钥、服务器、用户或跳过确认。文件传输或账号操作期间不接受冲突的指令。桌面快捷方式的单独授权不适用于外部应用。此接口没有后台广播或静默注册功能。

## 仅打开指定页面

织径使用 `weavepath` 协议。从另一个应用发起[链接导航](../entry/src/main/ets/vpn/Launcher.ets)时，使用 `ohos.want.action.viewData` 和 `entity.system.browsable`。需要明确指定目标时一并设置本应用的包名和 `EntryAbility`。示例如下。

| 地址 | 打开的内容 |
| --- | --- |
| `weavepath://navigate/main/devices` | 设备列表 |
| `weavepath://navigate/main/devices/workstation` | 当前网络中唯一匹配的本机或远端设备。使用设备名称或稳定 ID，路径段需要按 URI 编码 |
| `weavepath://navigate/main/exit-nodes` | 出口列表 |
| `weavepath://navigate/main/exit-nodes/location/us` | 出口列表，位置路径不会自动选择或启用节点 |
| `weavepath://navigate/main/files` | 文件收发 |
| `weavepath://navigate/settings` | 设置 |

链接中不能附带用户信息、密钥、查询或片段。格式错误、编码斜杠和非法路径会被忽略。设备重名或未连接时由用户手动选择。链接不提交文件、不启动 VPN 或执行账号操作。系统对[跨应用链接](https://developer.huawei.com/consumer/en/doc/harmonyos-guides/applinking-cross-platform/)的处理可能随设备版本变化。
