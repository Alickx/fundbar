<p align="center">
  <picture>
    <source media="(prefers-color-scheme: light)" srcset="docs/promo/hero-light.png">
    <img src="docs/promo/hero-dark.png" width="100%" alt="FundBar：基金动态，抬眼可见。主窗口展示自选分组、持仓收益、净值走势与行业配置，旁边是菜单栏小窗。">
  </picture>
</p>

<p align="center">
  <strong>FundBar</strong> 是一款开源的 macOS 菜单栏基金工具。<br>
  抬眼看涨跌，点开看细节。不用注册，也不用配置 API Key。
</p>

<p align="center">
  <a href="https://fundbar.alickx.dev/"><strong>官网 ↗</strong></a> ·
  <a href="https://github.com/Alickx/fundbar/releases/latest"><strong>下载 macOS 版 ↓</strong></a> ·
  <a href="#从菜单栏到持仓分析">功能全景</a> ·
  <a href="#安装与上手">安装与上手</a> ·
  <a href="docs/DEVELOPMENT.md">开发指南</a>
</p>

<p align="center">
  <a href="https://github.com/Alickx/fundbar/actions/workflows/build.yml"><img src="https://github.com/Alickx/fundbar/actions/workflows/build.yml/badge.svg" alt="构建状态"></a>
  <img src="https://img.shields.io/badge/macOS-Apple%20Silicon%20%7C%20Intel-222222?logo=apple&amp;logoColor=white" alt="支持 Apple Silicon 与 Intel Mac">
  <a href="https://opensource.org/license/mit"><img src="https://img.shields.io/badge/License-MIT-blue" alt="MIT License"></a>
</p>

---

## 从菜单栏到持仓分析

### 01 / 随时看一眼

- **涨跌留在菜单栏。** 选择显示持仓当日收益、自选平均涨跌，或只留图标。点击展开小窗，基金涨跌和上证、沪深 300、创业板指数一起看。
- **持有归持有，关注归关注。** 按名称搜索或粘贴多个六位代码批量添加，拖动排序；在主窗口和小窗都能切换分组。
- **盘中有估值，盘后看净值。** 当日净值公布后自动切换；还能回看近期估值与实际净值的差距。可选盘中涨跌、净值公布和止盈止损提醒。

### 02 / 把每一笔收益算清楚

- **从简单的份额和成本开始。** 也可以逐笔记录买入、卖出与分红，自动计算份额、成本和已实现收益；买入可直接填金额与手续费，按成交净值折算份额。
- **在走势图上回看买入点。** 从近 1 月到成立以来，可看最大回撤、净值修复、年化收益与波动；可叠加最多三只基金对比。近 3 年更换过经理的基金，还能从现任经理上任日看起。
- **需要时分享或带走。** 一键复制不含金额的今日收益图、导出持仓 CSV，或把自选和交易记录打包备份。自选、持仓和交易记录存于本机。

### 03 / 看懂基金买了什么

- **拆开一只基金。** 查看行业配置和个股的行业概念，切换最近四个季度的重仓股披露。
- **合起来看整个组合。** 「组合透视」汇总持有基金的行业与股票敞口，显示基金之间的重合，帮你看清分散持有背后的集中度。

界面支持浅色、深色与跟随系统。封面使用示例持仓与缓存行情；可单独查看[浅色](docs/promo/main-light.png)和[深色](docs/promo/main-dark.png)主窗口原图。

---

## 安装与上手

1. 从 [最新 GitHub Release](https://github.com/Alickx/fundbar/releases/latest) 下载 `.dmg`。同一个通用安装包支持 Apple Silicon 和 Intel Mac。
2. 打开 DMG，将 **FundBar.app** 拖入「应用程序」，启动后去菜单栏找 FundBar 图标。
3. 搜索基金，点进一只基金看详情。在「我的持仓」录入份额和成本，或点「记一笔交易」。只想观察的基金，可添加到单独的关注分组，不会计入菜单栏持仓收益。

<details>
<summary>首次打开被 macOS 拦截？</summary>

默认构建使用 ad-hoc 签名，尚未经过 Apple 公证。确认 DMG 来自本仓库后，在终端执行以下命令，再重新打开应用：

```sh
xattr -dr com.apple.quarantine /Applications/FundBar.app
```

仅在首次手动安装被拦截时需要执行；应用内更新不会附带隔离标记。

</details>

| 快捷键 | 操作 |
| --- | --- |
| `⌘ R` | 刷新数据 |
| `⌘ ,` | 打开设置 |
| `⌘ W` | 关闭主窗口，保留菜单栏运行 |
| `⌘ Q` | 退出应用 |
| `⌃ ⌥ F` | 在任何应用中打开或收起小窗（需在设置中开启） |

除全局快捷键外，快捷键在 FundBar 窗口活动时使用。右键菜单栏图标可刷新、分享、打开设置或退出。

## 估值与数据边界

FundBar 从天天基金 / 东方财富获取基金资料和历史净值，从腾讯财经获取股票行情。盘中估值由最近可获取季报的前十大重仓股与股价推算，再按股票仓位折算，**不等于基金公司公布的实际净值**。默认在可用于估算的重仓股覆盖不到基金净资产的 **20%** 时只显示已公布净值；ETF 联接、QDII 等基金因此可能没有盘中估值。

应用数据保存在 `~/Library/Application Support/FundBar/`。估值方法、覆盖率、刷新频率和收益计算口径详见[数据与估值说明](docs/DATA.md)。本项目不构成投资建议。

## 从源码运行

在 macOS 上安装 **Go 1.27.3 或更新版本**：

```sh
git clone https://github.com/Alickx/fundbar.git
cd fundbar
go run .
```

运行 `go tool mygo build -platform darwin/universal` 生成通用应用与 DMG，产物位于 `build/darwin-universal/`。测试与签名发布见[开发指南](docs/DEVELOPMENT.md)。

<p align="center">
  <a href="https://github.com/Alickx/fundbar/issues">反馈问题</a> ·
  <a href="https://github.com/Alickx/fundbar/pulls">参与贡献</a> ·
  <a href="CHANGELOG.md">更新日志</a> ·
  <a href="https://opensource.org/license/mit">MIT License</a><br>
  <sub>Built with Go &amp; <a href="https://github.com/egoist/mygo">MyGo</a> · 第三方数据的使用受各提供方条款约束</sub>
</p>
