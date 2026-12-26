# doro 离线示例

## 第一次运行

从仓库根目录执行。源码方式需要 Go 1.26 和已缓存的依赖。已有本地二进制时，
脚本命令中的 `go run .` 可以换成 `doro`。全程无需模型、账号或外部服务。

```sh
go run . run --trust-mode=false examples/basic/average.js
```

应看到 `{"averageMs":25,"samples":4}`。脚本最后的表达式就是返回值。
`--trust-mode=false` 关闭默认本机预设，纯 JavaScript 和 `inputs` 仍可用。
每次 `doro run` 都创建一个新窗口，退出时关闭。以下三个基础例子均不写文件，无需清理。

### 给同一个程序换参数

```sh
go run . run --trust-mode=false --inputs '@examples/basic/timings.json' examples/basic/slow.js
go run . run --trust-mode=false --inputs '{"ms":[4,9,20],"limit":9}' examples/basic/slow.js
```

[slow.js](basic/slow.js) 选出达到阈值的耗时，依次返回 `[35,41]` 和 `[9,20]`。
`--inputs` 放在文件名之前，接受 JSON 对象或 `@文件`。传 `[]` 时 CLI 拒绝运行，
传 `{}` 时脚本报告缺少有效的 `ms` 或 `limit`。命令中的引号适用于 Bash 和 PowerShell 7.3+。

### 加载本地 CommonJS

```sh
go run . run --preset readonly --modules-dir examples/basic/modules --inputs '@examples/basic/timings.json' examples/basic/report.js
```

[report.js](basic/report.js) 用 `require("latency")` 加载本地的
[latency.js](basic/modules/latency.js)，输出 `{"medianMs":26.5}`。
这里只挂载只读预设与指定模块目录，无需 npm。去掉 `--modules-dir` 后无法加载模块。

## 统计目录与 JSONL

用 `coding` 在新的临时目录生成合成请求，再用 `readonly` 递归统计。
脚本路径从仓库根目录解析，`--workdir` 和 `--confine-workdir` 把文件操作限制在临时目录中。

PowerShell 7.3+

```powershell
$dir = [System.IO.Directory]::CreateTempSubdirectory("doro-data-").FullName
go run . run --preset coding --workdir $dir --confine-workdir examples/analysis/generate.js
go run . run --preset readonly --workdir $dir --confine-workdir examples/analysis/summarize.js
```

Bash

```sh
dir="$(mktemp -d)"
go run . run --preset coding --workdir "$dir" --confine-workdir examples/analysis/generate.js
go run . run --preset readonly --workdir "$dir" --confine-workdir examples/analysis/summarize.js
```

[生成器](analysis/generate.js) 返回 `{"generated":2}`。若已有 `logs` 就停止。
[汇总程序](analysis/summarize.js) 返回以下结果。说明文件也计入文件数，只有
`.jsonl` 的非空行计入请求数，5xx 计入失败数。

```json
{"directories":2,"files":3,"jsonl":2,"requests":5,"failures":2}
```

本例适合小数据。超过 100 个可见条目、单文件读取截断（8 KiB）、坏行或状态码错误
都会停止统计。用完后删除本次新建的临时目录及其中的 `logs`。

## 并行运行三条命令

[batch.js](automation/batch.js) 用 `coding` 预设的 `$` 和 `Promise.all` 并行运行
三次 [slow.js](basic/slow.js)。最后一个参数指定可信的本地 doro 二进制。
若已在 PATH 中安装，可直接执行以下命令。

```sh
doro run --preset coding --workdir . --confine-workdir --inputs '@examples/basic/timings.json' examples/automation/batch.js doro
```

若从源码开始，先按上一步的第一行创建临时目录并设置 `$dir`，再运行以下两行（Bash 和 PowerShell 7.3+）。

```sh
go build -o "$dir/doro.exe" .
go run . run --preset coding --workdir . --confine-workdir --inputs '@examples/basic/timings.json' examples/automation/batch.js "$dir/doro.exe"
```

参数插值不会经过 shell。`--confine-workdir`
只约束受控工作目录，无法隔离子进程。第二条故意传错阈值，`.quiet().nothrow()`
让父程序收集退出码，其余结果仍按输入顺序返回。

```json
[{"limit":15,"count":3},{"limit":"typo","exit":1},{"limit":30,"count":2}]
```

命令本身不写文件。自行构建的临时二进制用完即可随临时目录删除。

## 离线回归

```sh
go test -count=1 -v ./verify -run '^TestExamples'
```

回归入口会构建本地二进制，把示例复制到空的临时工作区，隔离用户目录与 doro 环境变量，
检查实际输出和失败分支。测试结束自动清理。要强制 Go 离线解析依赖，可在当前进程设置
`GOPROXY=off`。
