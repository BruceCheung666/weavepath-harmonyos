# 第三方组件与许可

[MIT 许可证](LICENSE)适用于织径的原创代码。下列组件保留上游版权及许可。子模块的具体提交由主仓库的 Git 记录固定，运行 `git submodule status` 可查看当前版本。

| 组件 | 使用范围 | 许可原文 |
| --- | --- | --- |
| [Tailscale](https://github.com/tailscale/tailscale) | 网络核心、用户态网络栈、DNS、路由与 Taildrop | [BSD-3-Clause](https://github.com/tailscale/tailscale/blob/60bedf42fb5c6fe13639944422bd0d3104e6b7f4/LICENSE) |
| [Tailscale Android](https://github.com/tailscale/tailscale-android) | `libtailscale/ranges_calc`、`multitun.go`、`multitun_test.go` 和 `vpnfacade.go` | [BSD-3-Clause](https://github.com/tailscale/tailscale-android/blob/f942f70249cf41b7ac0f3bd29f1fbb65816ef1d1/LICENSE) |
| [Go](https://go.dev/) | 标准库、运行时和 ARM64 启动代码 | [Go license](https://go.dev/LICENSE) |

其余 Go 依赖见 [probe/go.mod](probe/go.mod) 和 [probe/go.sum](probe/go.sum)。构建使用 [Go overlay](probe/ohos/) 适配上游文件。分发源码时请保留相关版权声明、许可条款和免责声明。

发行构建根据 ARM64 实际编译的依赖图运行 [scripts/notices.py](scripts/notices.py)，收集项目、Go 工具链和所用模块及相关子目录的许可与声明文件，生成 `entry/src/apptest/resources/rawfile/open_source.json`。该文件随应用打包，可在「开源许可」中查看。

分发二进制时请保留随包声明。新增依赖或变更构建标签时，请核对各组件的许可和额外声明要求，尤其是模块子目录中的独立许可。
