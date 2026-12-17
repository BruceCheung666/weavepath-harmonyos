# 参与织径开发

提交问题时，请说明设备类型、HarmonyOS 版本、可复现的操作、期望结果和实际现象。涉及连接问题时，请说明使用 IP 还是域名、是否启用了子网路由、出口节点或应用分流。请用示例地址替代真实网络信息。

## 代码结构

| 路径 | 职责 |
| --- | --- |
| [entry/src/main/ets](entry/src/main/ets/) | ArkUI 页面、系统 VPN 扩展、设备和文件交互 |
| [probe/bridge](probe/bridge/) | ArkTS 与 Go 之间的 N-API 接口 |
| [probe/mobile](probe/mobile/) | Tailscale 后端、节点状态、路由、DNS 和 Taildrop |
| [probe/ohos](probe/ohos/) | Go 运行时、网络接口和上游源码的 HarmonyOS 适配 |
| [third_party](third_party/) | 固定版本的 Tailscale 和 Tailscale Android 子模块 |
| [tests](tests/) | 客户端、打包、模拟器与设备测试 |
| [scripts](scripts/) | 许可收集、签名和发行包检查 |

## 运行测试

先[配置构建环境](docs/build.md)。以下命令从仓库根目录执行，不需要连接真机或登录个人账号。

```sh
git submodule update --init --recursive
python3 -B -m unittest discover -s tests -p 'test_*.py'
"${DEVECO_HOME:-/Applications/DevEco-Studio.app/Contents}/tools/node/bin/node" --test tests/vpn-client.cjs
```

单独验证网络核心时，先生成与构建脚本相同的 Go overlay。只在 `probe/out/` 生成临时文件，上游源码保持不变。

```sh
(
  cd -P probe
  export GOTOOLCHAIN=go1.27.5
  python3 -B ohos/dns_overlay.py
  go test -mod=readonly -tags=harmony_dns,ts_omit_netlog -overlay=out/dns-overlay.json \
    ./... github.com/tailscale/tailscale-android/libtailscale/ranges_calc
  go test -mod=readonly -tags=harmony_dns,ts_omit_netlog -overlay=out/dns-overlay.json \
    -run '^TestHarmony' tailscale.com/feature/taildrop
)
```

涉及应用清单、原生库或发行流程时，请同时运行 `./build.sh --release` 和 `./build.sh --verify-release`。设备测试脚本可能覆盖安装应用或中断 VPN，仅在授权的测试设备上运行。

## 更新上游依赖

普通开发使用主仓库记录的子模块提交。更新依赖时，请在对应子模块中检出经过审查的上游提交，更新 [go.mod](probe/go.mod) 中的版本和必要的校验和，并在主仓库暂存子模块指针。不要提交第三方仓库的完整源码或依赖本机绝对路径。

升级 Tailscale 时，请检查 [DNS 和网络适配](probe/ohos/dns_overlay.py)的源码匹配条件。升级 Go 时，还需复核 [ARM64 运行时适配](probe/ohos/overlay.py)以及 TLS 重定位。两种更新都应运行主机测试和 ARM64 构建，并核对[第三方许可](THIRD_PARTY_NOTICES.md)。

## 提交变更

每个 Pull Request 尽量只解决一个问题。描述用户可见的变化和验证方法，修复缺陷时附上回归测试。提交前运行 `git diff --check` 和 `git status --short`，确认没有签名材料、登录凭据、设备日志或构建产物。新增第三方代码时请保留原始版权和许可声明。
