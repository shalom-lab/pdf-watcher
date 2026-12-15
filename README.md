# pdf-watcher

<div align="center">

<img src="logo.svg" alt="pdf-watcher logo" width="128" />

**从文件夹识别 PDF / DOCX（ZIP 会自动解压），核对题录与文集后收进 Zotero 10**

[![Platform](https://img.shields.io/badge/platform-Windows-0078D4?logo=windows&logoColor=white)](https://github.com/shalom-lab/pdf-watcher)
[![Go](https://img.shields.io/badge/Go-1.26.2+-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Zotero](https://img.shields.io/badge/Zotero-10%20Local%20API-CC2936)](https://www.zotero.org/)

**[下载最新版 pdf-watcher.exe（Windows x64）](https://github.com/shalom-lab/pdf-watcher/releases/latest/download/pdf-watcher.exe)** · [版本说明](https://github.com/shalom-lab/pdf-watcher/releases/latest)

</div>

[中文使用指南](assets/guide/README.zh-CN.md) · [English user guide](assets/guide/README.en.md)

## 快速开始

1. 在 Windows 10 / 11 上打开 Zotero 10，在 **设置 → 高级** 中勾选「允许本计算机上的其他应用程序与 Zotero 通信」。
2. 双击 `pdf-watcher.exe`，或在 exe 所在目录用 PowerShell 运行 `.\pdf-watcher.exe`。启动通知会显示监听状态；左键或右键点击任务栏通知区域的托盘图标，选择 **添加目录**。启动失败会弹出错误说明。
3. 在 **打开设置 → 模型服务** 配置至少一项启用且有 API 密钥的模型。把 PDF、DOCX 或 ZIP 放入监听目录。遇到 ZIP 时程序会先解压到同一文件夹，再处理其中的 PDF/DOCX。同名文件会自动加序号，保留原件。坚果云请选择文件已完整下载的标准同步目录。文件的大小和修改时间连续 1 分钟不变后才开始识别；再次变化会重新计时。
4. 收到通知后点 **查看详情**，核对论文和目标文集，再点 **确认入库**。首次写入时，在 Zotero 的授权框中选择 **Always Allow**。

## 确认时能看到什么

| 在「待确认」中看到 | 点击确认后的结果 |
| --- | --- |
| 论文题名、第一作者、年份、题录来源和**目标文集**，例如 `pdf-watcher / JW1` | 在目标文集中建立文献条目，将原件复制到 Zotero 存储 |
| **目标文献**和**挂到已有条目** | 将补充材料挂到显示的论文下。补充材料先到时，会等待匹配的正文入库 |
| `[待核验] 文件名` 和原因 | 由你打开原件核对，决定是否以占位条目保留附件 |

详情页可以打开原文件或 DOI。两个监听目录同名时，自动文集名称会带上父目录，例如 `A/test` 和 `B/test`。已指定的文集会显示 Zotero 中的完整层级，暂时读不到名称时显示文集键。

关闭通知后，可从托盘 **待确认** 继续，重启后待办仍在。确认前请保留原文件。上传中断时也可以在这里重试，程序会沿用已经创建的条目和附件。想让新识别且已核验的文献直接入库，可在 **系统设置** 勾选 **已核验文献自动入库**。

## 题录如何核验

每份文献都要由已配置的 AI 模型辨认题名和标识符，引用字段仍由 Crossref 或 PubMed 核验。缺少可用模型或密钥时，文件暂存到本机 SQLite，配置完成后继续处理。模型调用失败时暂缓入库，之后重试。程序在本机读取 PDF 内嵌标题、主题和前 4 页文字，或 DOCX 的开头文本，辅助核对模型线索。复杂 PDF 版面可借助本机 PATH 中的 Poppler `pdftotext` 重读首页。

按标识符查到的记录，还要与文档题名核对。仅按题名搜索时，程序要求规范化题名匹配，并在文档开头找到库中作者的姓氏。两库都有记录时会交叉核对，结果冲突或证据不足的文件进入待核验流程。

### 模型识别

在托盘 **打开设置 → 模型服务** 添加 OpenAI 或 DeepSeek 配置。填入密钥，点 **获取模型**，选好模型后 **测试连接**。可保存多组配置并设定默认项。程序先用默认项，调用失败或线索为空时，再依次尝试其他已启用且有密钥的配置。

**模型在识别阶段接收文件，早于 Zotero 入库确认。** 默认发送完整 PDF。在「系统设置」中填 1–50 可限制只上传前几页，裁剪失败时暂缓识别。DOCX 最多发送开头 3,000 字。为匹配补充材料，模型还会收到文件名、同批文档和当前库最近最多 40 条已核验入库记录的规范化题名、标识符、文件名及匹配字段。PDF 须选支持文件输入的模型，DeepSeek 文件解析使用 `deepseek-flash`。程序为临时上传设置一小时过期，并在调用结束后请求删除。模型提供检索线索，引用字段取自核验后的 Crossref 或 PubMed 记录。

## 设置与本机数据

托盘 **打开设置** 会打开本机网页，支持中文和英文。**参数说明** 按设置页分组说明 YAML 字段。需要用记事本编辑时，点页面的 **打开 YAML**，或托盘 **帮助 → 编辑配置**。

| `%APPDATA%\pdf-watcher\` 下的文件 | 用途 |
| --- | --- |
| `settings.yaml` | 模型、监听目录、Zotero、本机界面与运行设置。保存后热加载，更换 Zotero 本地 API 地址后自动更新连接 |
| `index.db` | SQLite 保存待确认记录、文件指纹和已入库条目映射。后续附件只匹配本程序处理过的条目 |
| `logs\` | 按天记录识别、授权和入库结果；设置页的「运行日志」实时显示当天最近 200 条 |

日志默认保留最近 **30 天**，在 **系统设置 → 日志保留天数** 可调整；填 `0` 表示不自动清理。清理只针对 `logs\` 中按日期命名的 `.log` 文件，不影响 `index.db`。

Zotero 暂时不可用时，文件进入等待队列。等待 Zotero、模型配置或重试的任务与待确认记录保存在 SQLite，重启后可继续处理。暂停目录后暂缓处理，恢复后继续。已移除目录或新增忽略规则命中的等待任务会被清除。启动时不补扫目录。

## 从源码构建

在 Windows 上使用 Go 1.26.2 或更高版本，从项目根目录运行：

```powershell
go test ./...
go run github.com/tc-hib/go-winres@latest make --arch amd64 --in winres/winres.json
go build -ldflags="-H=windowsgui -s -w" -o pdf-watcher.exe .
```

发布物为单个 Windows exe。托盘图标来自 `assets/icon.ico`；资源编译会把同一套小眼睛打进 exe，供资源管理器显示。网页设置和中英文指南一并内嵌。

GitHub Actions 在提交到 `master` 或向该分支发起拉取请求时运行 Windows 测试和构建。推送形如 `v1.2.3` 的版本标签后，同一流程会把通过测试的 `pdf-watcher.exe` 发布到对应的 GitHub Release。

---

<div align="center">

**如果这个项目对您有帮助，请给个 ⭐ Star！**

Made with ❤️ by [shalom-lab](https://github.com/shalom-lab)

</div>
