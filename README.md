# cliproxyapi-plugin-dot（codex-aeon）

为原版 CLIProxyAPI（CPA）增加 Codex Dot 模型 `dot-gpt-6.3-astra` 和 `dot-gpt-6.2-sol` 的独立 Go ABI 插件，无需修改宿主源码。

## 适用环境

- 仅支持 **Linux glibc** 宿主（`linux/amd64` 与 `linux/arm64` 双架构）。CPA 的 Linux 发行版必须使用带 CGO 的默认 glibc 包，不能使用 musl/OpenWrt 的 `*_no-plugin` 包。
- 前提：宿主已有可用的**文件型 Codex OAuth 登录**；插件只读取已有登录，不提供登录入口，也不会刷新或改写凭据。
- 全局必须开启 `plugins.enabled: true`，否则插件文件即使已安装也不会加载。

## 通过 CPA 面板商店安装

在 CPA 管理面板的 YAML 编辑器中合并以下配置，保留已有的插件和源：

```yaml
plugins:
  enabled: true
  store-sources:
    - "https://raw.githubusercontent.com/qihang518887/cliproxyapi-plugin-dot/main/registry.json"
```

- **注意：首个 Release 发布前该源不可用**。
- 源可用后，在 CPA 面板插件商店中找到 `codex-aeon` 并点击安装；宿主会按自身架构下载 `<id>_<version>_linux_<arch>.zip`、校验 `checksums.txt` 并热加载。也可手动将对应架构的 `codex-aeon.so` 放入 `plugins/linux/<arch>/` 目录。
- 不带 `dot-` 的原生模型、登录、令牌刷新、图片与额度仍由 CPA 原生处理。

## 限制与未验证范围

- **真实账号未验证**：离线测试使用模拟上游与合成账号验证了三协议、工具往返、取消与错误处理；尚未通过真实 Codex OAuth 账号验证 Dot 调用与远端中断。
- **静态模型列表**：`dot-gpt-6.3-astra`、`dot-gpt-6.2-sol` 始终注册，不代表当前账号一定有上游调用权限。
- **非原生多账号调度**：按 `host.auth.models` 和 `host.auth.get_runtime` 取首个可用文件型 Codex OAuth 账号，不继承原生选号、按账号重试或账号专属代理策略；不跨账号恢复会话。账号切换需自行重启会话。启用前应确认本 CPA 实例的调用者都允许使用该账号。
- **API Key 边界**：仅有 API Key、无可用 Codex OAuth 文件时，插件模型虽可见但调用会失败。
- **同名 OpenAI 兼容配置**：若同名 provider 已配置为 OpenAI 兼容渠道，原生执行器优先。
- 动态库属于宿主进程内受信代码，请只从可信来源获取并核对校验和。

## 本地构建与打包

构建依赖与插件目录同级的宿主源码仓库 `../dev`（`go.mod` 通过 `replace` 指向它），需 Go 1.26.10+ 并启用 CGO。交叉编译 Linux `.so` 建议在 Linux 环境或对应架构容器内进行（跨架构 CGO 需对应 C 交叉工具链）：

```bash
# 在 cliproxyapi-plugin-dot/ 目录执行；go.mod 使用同级 ../dev 的依赖
# 输出目录需按 amd64/codex-aeon.so 与 arm64/codex-aeon.so 组织
export CGO_ENABLED=1 GOOS=linux
GOARCH=amd64 go build -mod=readonly -trimpath -buildmode=c-shared \
  -ldflags "-X main.author=qihang518887 -X main.repository=https://github.com/qihang518887/cliproxyapi-plugin-dot" \
  -o dist/input/amd64/codex-aeon.so .
GOARCH=arm64 go build -mod=readonly -trimpath -buildmode=c-shared \
  -ldflags "-X main.author=qihang518887 -X main.repository=https://github.com/qihang518887/cliproxyapi-plugin-dot" \
  -o dist/input/arm64/codex-aeon.so .

# 生成商店发布物（registry.json、双架构 ZIP、checksums.txt）
python3 scripts/package-linux.py qihang518887/cliproxyapi-plugin-dot dist/input dist/output
```

离线测试：

```bash
go test -race -mod=readonly -count=1 ./...
```

Windows 本机宿主加载回归测试另见 `./test.ps1`（若存在 `bin/codex-aeon.dll` 会一并做正式产物冒烟测试）。正式 Release tag 使用 `v<version>`（如 `v0.2.1`），去掉前导 `v` 后须与 `main.go` 中 `Version` 一致。

## 来源与许可

- 移植参考：[DaBinBinah/chatgpt-dot-bridge](https://github.com/DaBinBinah/chatgpt-dot-bridge)。
- 许可：MIT（保留原作者 2026 DaBinBinah 版权声明与 [LICENSE](LICENSE) 全文，发布物 ZIP 内均附带 `LICENSE`）。
