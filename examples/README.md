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

## 离线回归

```sh
go test -count=1 -v ./verify -run '^TestExamples'
```

回归入口会构建本地二进制，把示例复制到空的临时工作区，隔离用户目录与 doro 环境变量，
检查实际输出和失败分支。测试结束自动清理。要强制 Go 离线解析依赖，可在当前进程设置
`GOPROXY=off`。
