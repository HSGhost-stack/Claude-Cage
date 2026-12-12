# 手机工作台插件

从 Cage 0.2.14 起，电脑内置一份手机工作台，默认启用。已能从电脑加载工作台的 Android 0.2.13 及以上版本可以直接使用。手机连接电脑时，电脑会向官方插件仓库的 `mobile-ui/index.json` 查询更新，无需手动在插件市场安装。

手机工作台 1.0.1 支持[插件会话视图与能力协商](mobile-agent-views.md)。最低版本用于决定能否加载界面，具体操作还要检查当前主机、会话来源及账号提供的能力。

## 更新与回退

电脑按清单中的 `minCage` 筛选兼容版本，再按 `pluginVersion` 选出比当前版本更新的最高版本。多个手机共用一次检查，正常检查间隔为 15 分钟，网络失败后最早 1 分钟再试。没有手机连接时不会定时轮询。

手机本次连接最多等 2 秒。网络慢时先显示上次校验通过的兼容版本或电脑内置版本，电脑继续后台下载，最长 45 秒。下次重连时使用已下载的更新。更新时不会切换已打开的页面或中断会话。

电脑和手机分别验证发布签名及文件内容。签名无效、版本不兼容、文件损坏或缓存写入失败时，电脑保留已有版本。电脑升级或重启时会重新验证本地缓存。若电脑未提供可用的签名界面，手机改用 APK 自带的工作台。

## 单独发布界面

项目列表、会话界面、文案、样式和现有接口支持的交互可以单独发布。增加电脑 API 要先发布兼容的 Cage，修改原生扫码、配对、系统权限等功能仍需发布 APK。新版工作台要兼容现有的手机壳，对可选原生接口做能力检测。

1. 在 `mobile/workbench.json` 提高 `pluginVersion`，例如从 `1.0.0` 改到 `1.0.1`。仅在依赖更新的电脑端 API 时提高 `minCage`。两个版本均使用三段数字，独立于主程序的发版节奏。
2. 确保本地插件仓库已同步最新的 `main`。在 Cage 源码根目录安装前端依赖、测试、生成插件。签名私钥放在仓库之外。下面以 PowerShell 为例。

```powershell
npm ci --prefix ui
npm test --prefix ui
node scripts/publish-mobile-ui.mjs --repo "E:\Project\cage-plugins\cage-plugins" --key "C:\CageKeys\cage-update-signing.pem"
```

3. 检查插件仓库的 `mobile-ui/`，将新增的 `.gz` 与更新后的 `mobile-ui/index.json` 一起提交并推送到官方插件仓库的 `main`。脚本只准备本地文件。官方工作台有独立的签名和更新机制，无需重建普通插件市场的 `dist/` 和根目录索引。保留旧包供缓存了旧索引的电脑使用。
4. 重连手机验证。若要回退已发布的界面，用上个正常版本的源码和更高的 `pluginVersion` 重新发布，以防旧包意外覆盖新版。

如需复用 Windows 发布构建已经签名的工作台，可以用下列命令替代第 2 步中的生成命令。相同的插件版本只能对应一份清单，两种构建方式选一种即可。

```powershell
node scripts/publish-mobile-ui.mjs --repo "E:\Project\cage-plugins\cage-plugins" --from "E:\CageBuild\src\internal\workbench\web"
```

## 包格式

插件源在 `HSGhost-stack/cage-plugins` 的 `main/mobile-ui/`。索引保留每个最低兼容版本对应的最新签名清单，以便旧主机继续获得兼容版本。每条清单沿用手机已有的 `/api/mobile/ui/manifest` 响应格式，发布签名覆盖插件版本、最低兼容版本、文件名、大小和 SHA-256。包名是清单原始字节的 SHA-256 加 `.gz`，内容按清单顺序拼接所有文件后用 gzip 压缩。电脑按清单逐项核对并在全部验证成功后原子替换缓存，手机仍按原有接口取文件。
