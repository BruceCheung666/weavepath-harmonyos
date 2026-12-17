# 构建、签名与验证

以下步骤在 macOS 上执行，产物面向 HarmonyOS ARM64 手机和平板。请在仓库根目录运行命令。

## 环境

| 工具 | 用途 |
| --- | --- |
| Git | 获取主仓库和两个固定版本的子模块 |
| Go 1.27.5 | 运行网络核心测试并交叉编译 ARM64 动态库。脚本通过 `GOTOOLCHAIN` 选择版本 |
| Python 3 | 生成 Go overlay、收集许可和检查发行包 |
| DevEco Studio 26 | 使用内置 Node.js、JDK、OHPM、Hvigor、HarmonyOS SDK 和 Native 工具链 |
| OpenSSL | 检查本地发布证书与 Profile |

DevEco Studio 的默认路径为 `/Applications/DevEco-Studio.app/Contents`。如使用其他路径，请设置 `DEVECO_HOME`。自定义 SDK 和 Native 工具链可分别通过 `DEVECO_SDK_HOME` 和 `OHOS_NATIVE_HOME` 指定。

```sh
git submodule update --init --recursive
git submodule status
./build.sh
```

首次构建需要联网下载依赖。脚本运行 ArkTS 客户端测试和 Go 测试，通过 N-API 桥连接 Go 动态库，最后调用 Hvigor 打包。修改 Go 或 C 源码后，请重新运行构建脚本以刷新动态库。

## 安装到设备

1. 在 DevEco Studio 打开仓库根目录，选择 `default` 产品。在 **Project Structure → Signing Configs** 配置本机签名，确保目标设备已获授权。签名材料保存在本地，提交前检查 `build-profile.json5` 中没有凭据。
2. 运行 `./build.sh`。在 `entry/build/default/outputs/default/` 查找 `entry-default-signed.hap`。如果只生成了 `unsigned.hap` 结尾的文件，请检查签名设置。
3. 通过 DevEco Studio 的 Run 安装，或使用 SDK 中的 `hdc`。以下命令适用于只连接了一台已授权设备的情况。

```sh
hdc list targets
hdc install entry/build/default/outputs/default/entry-default-signed.hap
```

安装后按照[首次连接步骤](../README.md#开始使用)验证系统 VPN 授权和登录。请使用专用测试网络，避免打断现有 VPN。

## 打包发行版

```sh
./build.sh --release
./build.sh --verify-release
```

`apptest` 产品使用包名 `pub.cld.weavepath`。未配置本地发行签名时，构建会生成未签名 APP，供发布平台签名。APP 是分发包，不能作为 HAP 直接安装到真机。发布自己的应用时，需要使用自己控制的应用标识、证书和 Profile，并同步更新相关配置。

如需本地签名，在 DevEco Studio 为 `apptest` 配置 `weavepathRelease`，使用与应用包名匹配的发布证书和 AppGallery Profile。运行以下命令可强制要求有效签名。

```sh
./build.sh --release --signed
./build.sh --verify-release --signed
```

构建脚本在 `build/apptest/` 输出 APP、SHA-256 校验文件和 JSON 检查报告。[校验脚本](../scripts/release.py)核对应用清单、架构、原生库、测试代码隔离和许可清单。校验已有产物时，请保留对应的本地构建目录。构建和校验命令不会上传应用。

## 常见问题

- **缺少子模块或切换分支后构建失败**　运行 `git submodule sync --recursive`，再运行 `git submodule update --init --recursive`。若子模块有自己的改动，请先保存。
- **Go 找不到 multiTUN 或 VPNFacade**　请使用[带 overlay 的测试命令](../CONTRIBUTING.md#运行测试)。直接运行 `go test ./...` 不会加载适配文件。
- **提示 native library 缺失**　先执行仓库根目录的构建脚本，再从 IDE 运行。检查 SDK 下是否存在 `default/openharmony/native/llvm/bin/clang`。
