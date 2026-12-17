<img src="AppScope/resources/base/media/weave_icon.svg" width="80" alt="织径图标" align="right">

# 织径 WeavePath

织径是一个非官方的 **HarmonyOS 原生 Tailscale 客户端**。它通过系统 VPN 接入 Tailscale 网络，让手机和平板直接访问其他设备、内网服务和出口节点。界面使用 ArkTS 和 ArkUI，网络核心使用 [Tailscale](https://github.com/tailscale/tailscale) 的 Go 实现。

支持 ARM64 手机和平板，最低 HarmonyOS 6.0.0（API 20），目标 API 22。项目由 cld.pub 独立开发，与 Tailscale Inc. 无隶属关系。

## 功能

| 场景 | 支持的操作 |
| --- | --- |
| 登录与设备 | 浏览器登录、设备授权密钥、自建协调服务器、多账号切换、查看设备和测试连通性 |
| 内网访问 | MagicDNS、接受和发布子网路由、按应用选择哪些流量经过 VPN |
| 出口节点 | 使用其他设备作为出口，或将本机发布为出口节点 |
| 文件传输 | 通过 Taildrop 收发文件、文字和链接，接入系统分享面板 |
| 系统集成 | 桌面卡片、快捷菜单、通知、企业托管配置 |

## 开始使用

1. 在设备上安装已签名的 HAP。自行构建请参阅[构建与安装](docs/build.md#安装到设备)。
2. 断开设备上其他 VPN，打开织径，点击「连接 Tailscale」并允许系统创建 VPN。
3. 点击「打开浏览器登录」，使用你的 Tailscale 账号完成授权。若网络启用了设备审批，请等待管理员批准。
4. 看到「已连接 · VPN 已就绪」后，在设备列表中找到目标设备。用浏览器或其他应用访问它的 Tailscale IP，启用 MagicDNS 后也可以使用设备域名。

> **注意**
> 切换路由、更新应用分流规则或系统回收 VPN 时，部分流量可能经过普通网络。织径不提供系统级断网保护。仅在了解访问范围后发布子网或将本机设为出口节点。

[使用指南](docs/usage.md) · [托管配置与外部调用](docs/management.md)

## 从源码构建

以下命令适用于 macOS。需要 Git、Python 3、Go 1.27.5 和 DevEco Studio 26（包含 HarmonyOS SDK 与 Native 工具链）。

```sh
git clone --recurse-submodules --shallow-submodules --single-branch https://github.com/BruceCheung666/weavepath-harmonyos.git
cd weavepath-harmonyos
./build.sh
```

已克隆主仓库但缺少依赖时，运行 `git submodule update --init --recursive`。两个上游仓库都固定在 [third_party](third_party/) 下，其他 Go 依赖由 [go.mod](probe/go.mod) 和 [go.sum](probe/go.sum) 管理。

构建脚本先运行测试，再编译原生库并打包。HAP 输出到 `entry/build/default/outputs/default/`。真机安装需要在 DevEco Studio 中为 `default` 产品配置本地签名，详见[构建、签名与验证](docs/build.md)。

## 参与开发

欢迎通过 [Issues](https://github.com/BruceCheung666/weavepath-harmonyos/issues) 报告问题或提交改进建议。请附上系统版本、复现步骤和脱敏后的错误信息，避免上传登录链接、密钥或完整设备日志。

[贡献指南](CONTRIBUTING.md)包含代码目录、测试命令和上游依赖更新方式。

## 许可证

织径的原创代码采用 [MIT 许可证](LICENSE)。Tailscale 和 Tailscale Android 使用 BSD-3-Clause，其他第三方组件遵循各自的许可证。详见[第三方许可说明](THIRD_PARTY_NOTICES.md)。
