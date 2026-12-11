# GR52-S · 等行为减量（第一批：internal/suiteedit）

- 基线：`ffa0437bb051a858a0a71a58566e112c8298607c`
- 分支 / worktree：`claude/gorequest-shrink-1212` / `.worktrees/gorequest-shrink-1212`
- 日期：2026-12-12
- 验收级别：构建级 YOLO（§5），**构建级通过，测试未跑**
- 修订：2026-12-12 按独立验收修正 §1 的快照口径与 §8 的交付表述；代码与生产行数结论不变。

## 1. 计数口径与快照

口径：Git 跟踪的 Go 生产源码（`*.go` 且不以 `_test.go` 结尾）的物理行数；不移动文件、不压行、不改统计集合。测试、文档、生成物单独列出，只作解释，不并入生产行数。

每条统计都固定快照，不混用工作区与提交：

- **基线**一律直接读提交 `ffa0437` 的 Git 对象（`git ls-tree` / `git cat-file`），不受工作区、未提交文件或本报告修订影响。
- **当前生产/测试行数**读 HEAD 树。本修正提交不改变任何 Go 文件，因此 `d97cfd8` 的生产/测试数值仍有效。
- **全仓字节、文档行数只给基线**：本报告自身和 `result.txt` 都不计入，避免统计值随报告正文变化而失效（自引用）。

```sh
# 基线文件数与字节：按路径分项；全部路径来自不可变提交对象
git ls-tree -r -l ffa0437 | awk -F '\t' '{split($1,a," "); size=a[4]; path=$2;
  n++; total+=size;
  if (path ~ /\.go$/) { if (path ~ /_test\.go$/) {t_n++; t_b+=size} else {p_n++; p_b+=size} }
  if (path ~ /^docs\/.*\.md$/) {d_n++; d_b+=size}
  if (path ~ /\.md$/) {m_n++; m_b+=size} }
  END {printf "tracked %d/%d prod %d/%d test %d/%d docs_md %d/%d all_md %d/%d\n",
       n,total,p_n,p_b,t_n,t_b,d_n,d_b,m_n,m_b}'
# 812/11280906 prod 342/4464010 test 220/2159717 docs_md 161/1554700 all_md 167/1604419

# 指定提交的生产/测试物理行数（逐文件 cat-file 后求和；<ref> 取 ffa0437 或 HEAD）
git ls-tree -r --name-only <ref> | grep '\.go$' | grep -v '_test\.go$' \
  | while IFS= read -r f; do git cat-file -p "<ref>:$f"; done | wc -l
git ls-tree -r --name-only <ref> | grep '_test\.go$' \
  | while IFS= read -r f; do git cat-file -p "<ref>:$f"; done | wc -l
# ffa0437: 143234 / 66600；HEAD: 143219 / 66684
```

| 分项 | 快照 | 文件数 | 行数 | 字节 |
| --- | --- | ---: | ---: | ---: |
| Go 生产源码 | `ffa0437` | 342 | 143,234 | 4,464,010 |
| Go 生产源码 | HEAD（`d97cfd8`） | 342 | 143,219 | 4,463,795 |
| Go 测试源码（`*_test.go`） | `ffa0437` | 220 | 66,600 | 2,159,717 |
| Go 测试源码（`*_test.go`） | HEAD（`d97cfd8`） | 221 | 66,684 | 2,161,909 |
| 全部跟踪文件 | `ffa0437` | 812 | - | 11,280,906 |
| `docs/**/*.md` | `ffa0437` | 161 | 16,109 | 1,554,700 |
| 全部跟踪 `.md` | `ffa0437` | 167 | 16,741 | 1,604,419 |

提交后的文件总数：`git ls-tree -r --name-only HEAD | wc -l` 为 **814**，其中 `*_test.go` 为 **221**（基线 812/220 + 本卡新增等价测试 1 + 本报告 1）。该文件计数与报告正文字节无关；基线 812 与字节 11,280,906 来自提交对象，所以不随工作区或报告修订漂移。

生成物说明：`git grep -l 'Code generated' -- '*.go'` 只命中 `internal/sdkgen/go_backend.go`、`ts_backend.go` 中的生成头模板字符串，本快照没有自身标记为生成物的 Go 文件，因此生产计数中生成物为 0；不把源码移进模板或生成字符串。上述命令只读不可变提交/HEAD 对象，可随时重跑；测试用 `*_test.go` 单独排除，文档按 `^docs/.*\.md$` 单独统计，不并入生产行数。

## 2. 白名单改动与实际删减

改动文件（仅本任务白名单）：

- `internal/suiteedit/yaml_patch.go`：修改，`git diff --numstat` 为 `3 18`。
- `internal/suiteedit/shrink_equivalence_test.go`：新增 84 行（测试分项，不计入生产行数）。
- `docs/task-results/GR52-S.md`：本报告。

生产 Go 净变化：143,234 → 143,219（**-15 行**）。`suiteedit.go` 未改；全部导出 API 和调用点不变。

### 2.1 `equalStrings` → `slices.Equal`

- 调用点唯一：`patchStepNode`（`internal/suiteedit/yaml_patch.go:209`），由 `patchSteps`（同文件 `:181`）调用，`Save` 经 `PatchSuite`（`suiteedit.go:358`）进入。
- 旧实现：先比较长度，再按顺序逐元素比较。`slices.Equal` 的定义相同（长度相同且所有元素按序相等），`nil` 与空切片都判等，与旧实现一致。
- 比较结果之后的 `needs` 分支（空则 `mappingRemove`，非空则 `mappingSet(seqStrings)`）未改动；YAML 注释、键序、节点复用路径未改动。

### 2.2 `encodeDoc` 复用 `ensureTrailingNewline`

- `internal/suiteedit/yaml_patch.go:365` 改为 `return ensureTrailingNewline([]byte(sb.String())), nil`。
- `ensureTrailingNewline`（`suiteedit.go:665`）的条件与旧内联代码逐字等价：`len(b)==0 || b[len(b)-1] != '\n'` 时追加一个 `'\n'`；它在同包 `Save` 的新建草稿路径（`suiteedit.go:342`）已被调用。
- 编码器、缩进（`SetIndent(2)`）、`Close` 错误传播顺序均未变。

### 2.3 已检查但本轮不合并的簇

| 簇 | 位置 | 结论 |
| --- | --- | --- |
| `setString`/`setInt` 共享“定位标量后原地改写”核心 | `yaml_patch.go:306-321` | 提取公共 helper 净减约 1 行且增加间接层，安全优先，不做 |
| 清空字段时 `mappingRemove` 与 `setString` 的二选一模式出现两次 | `patchHeader` 与 `patchStepNode` | 提取后净减约 2 行，收益过小，不做 |
| `newStepNode` 中 `nodeFromValue` + 错误返回 + `mappingSet` 重复 4 次 | `yaml_patch.go:236-263` | 需新增包装 helper，净减约 3 行，本轮不做 |
| `normalizeRel`、`ensureTrailingNewline`、`mappingValue` 的跨包同名实现 | `suiteedit` vs `runner/prepare.go:500`、`core/yaml_preserve.go:144`、`core/yaml_strict.go:455` | 只能通过新内部包/导出 API 共享；§4 禁止把代码搬到别的包，列为候选 S1 |
| `draftFromSuite` 与 `BuildSuite` 的互逆映射 | `suiteedit.go:137-180`、`:235-271` | 统一会引入复杂中间抽象，且属同构转换，不做 |

## 3. 行为保持与回归用例

新增 `internal/suiteedit/shrink_equivalence_test.go`：

- `TestPatchNeedsNilEqualsEmpty`：草稿 `nil` needs 与磁盘 `needs: []` 判等时字段不被改写/删除；真实差异（`[setup]`）仍写回。
- `TestPatchOutputEndsInNewline`：`PatchSuite` 输出保持以换行结尾。

现有断言出处（未改动）：

- `suiteedit_test.go:172` `TestSuiteEditPreservesUntouchedYAML`：注释、键序、assert/extract/retry、`needs` 保留。
- `suiteedit_test.go:243` `TestSuiteEditRequestReferenceStability`：路径引用不误写为 id。
- `suiteedit_test.go:402`、`:436`：保存冲突与外部删除保护。
- `suiteedit_test.go:463`：已存在目标不覆盖。

以上回归与新增用例本轮**均未执行**（§5 只允许构建级）。获批后应跑：

```sh
go test -count=1 ./internal/suiteedit
go test -count=1 -race ./internal/suiteedit
go test -count=1 ./...   # 完整套件需另行批准
```

## 4. 本轮验收命令与结果

在 worktree 根目录逐条执行：

| 命令 | 结果 |
| --- | --- |
| `gofmt -l internal/suiteedit/suiteedit.go internal/suiteedit/yaml_patch.go internal/suiteedit/shrink_equivalence_test.go` | 无输出，退出 0 |
| `git diff --check` | 无输出，退出 0 |
| `go build ./...` | 退出 0 |
| `go vet ./...` | 退出 0 |
| `go test -run '^$' ./...` | 全部包编译/链接通过，`[no tests to run]`，退出 0 |

**构建级通过，测试未跑。**

## 5. 数字与减半缺口

| 项 | 行数 |
| --- | ---: |
| 基线生产 Go（ffa0437） | 143,234 |
| 本卡改动后生产 Go | 143,219 |
| 本卡净删减 | 15 |
| 目标上限（SPEC §5） | 71,617 |
| 当前剩余缺口 | 71,602 |

本卡实际 diff（生产文件）：`git diff --numstat ffa0437 -- internal/suiteedit/yaml_patch.go` → `3	18`。测试与报告文件按分项单列，不计入生产行数。

## 6. 仓库级减半候选（≥5，含门槛与归属）

规模均为第 1 节口径的生产行数；“证据缺口”表示尚未做逐函数重复度证明，不能当作已确认可删量。

| ID | 范围/包 | 规模证据 | 减量假设与兼容/回归门槛 | 证据状态 | 归属/避免冲突 |
| --- | --- | ---: | --- | --- | --- |
| S1 | 跨包工具：`internal/core`、`internal/runner`、`internal/suiteedit` | 本轮已见 3 组同名同义未导出 helper：`normalizeRel`（runner:500 / suiteedit:660）、`ensureTrailingNewline`（core/yaml_preserve.go:144 / suiteedit:665）、`mappingValue`（core/yaml_strict.go:455 / yaml_patch.go:269） | 建立 `internal/yamlutil`/共享契约后删除重复实现；门槛：`go build ./...` + 涉及包单测，导出 API 变更需集成人合入；预计数百行 | 证据：3 组精确重复；全仓扫描缺口 | 平台/core 线；需集成人建公共包，避免各 lane 各自搬代码 |
| S2 | `internal/desktop`（162 个生产文件） | 56,233 行；单文件最大 `mock_rule_editor.go` 1,498、`runner_editor.go` 1,369、`i18n.go` 1,258、`identity_management.go` 1,236、`network_ui.go` 1,226 | 合并重复的表单行/工具栏/校验渲染到 `uikit` 或专属组件；门槛：`go test ./internal/desktop`、`ui.NewTester` 断言入口可达、真实窗口抽查；不得动 `app.go`/`i18n.go` 公共所有权 | 规模证据充分；逐函数重复度缺口 | desktop 线；避开性能/属性/证明路文件 |
| S3 | `internal/core` 互操作编解码 | `openapi_import.go` 2,627 + `openapi_export.go` 1,840 + `interop_postman.go` 1,969 + `interop_portable.go` 1,667 + `interop_curl.go` 1,536 = 9,639 行；五文件共 151 个 `func` | 合并 `build*`/`convert*` 中重复的节点遍历与转换；门槛：现有导入导出往返/golden 断言逐字节兼容、路径安全用例；预计 1–3 千行 | 函数清单证据；具体可删量缺口 | core 编解码线；不碰 `core/model.go`、`project.go` 等集成人文件 |
| S4 | `internal/runner` + `internal/websocket` + `internal/protocolrun` | 7,145 + 3,131 + 1,946 = 12,222 行；`runner.resolveRequest`（prepare.go:489）与 `suiteedit.ResolveRequest` 解析顺序相同 | 统一请求引用解析/尝试循环/取消路径；门槛：loopback HTTP/GraphQL/WS 集成与 `-race`（LESSONS 并发规则），关闭标签/窗口的取消回归 | 跨包语义重复已见；可删量缺口 | 执行/协议线；并发路径必须单独 `-race` |
| S5 | `internal/docgen` + `internal/diagram` + `internal/markdown` + `internal/doctable` | 3,729 + 2,569 + 791 + 667 = 7,756 行 | 合并围栏/行号换算与文档节点遍历；门槛：golden Markdown/HTML/SVG、图表 ink 包围盒比例断言、亮暗两主题截图；F03 已暴露行号与围栏边界问题 | 历史缺陷证据；逐函数重复缺口 | 文档渲染线；不碰桌面文档视图 |
| S6 | `internal/sdkgen` + `internal/snippet` | 5,441 + 2,642 = 8,083 行 | 合并各语言生成器的公共转义/模板装载；门槛：生成物 golden、`tsc` 5.7+ 版本闸门（LESSONS 工具链规则）、不覆盖手写文件 | 模板集中但语言差异需证明；缺口 | 代码生成线；不与性能/证明路共享文件 |
| S7 | `internal/mockserver` + `internal/diagnostics` + `internal/platform` | 5,039 + 3,716 + 2,852 = 11,607 行 | 合并确定性匹配/采样/平台探测重复；门槛：`go test` 相关包、取消与端口回收用例 | 规模证据；扫描缺口 | 运行时线；先做包内重复扫描再派工 |

## 7. 达到减半的算术缺口

当前 143,219 行，目标上限 71,617 行，仍需再删 **71,602 行**。即使把除 desktop/core 外的所有包全部删光（其他包合计 48,761 行），desktop+core 仍剩 94,458 行，仍高出目标 22,841 行；若 desktop+core 只是各自减半，总量约 95,990 行，仍高出 24,373 行。因此减半不能靠小簇去重完成，必须在 S2/S3 等大模块做带等价证明的结构性删减，且每个候选都要按上表门槛验证后再计入。

## 8. 未完成项与限制

- 按 §5，本轮未执行普通测试套件、未执行 fuzz campaign、未执行基准或独立证明工具；新增/现有回归均未运行，命令已列于 §3。
- S1–S7 仅是经规模/局部重复证据筛选的候选，未实现，也未证明其可删量；不得把本报告候选当作已通过。
- 未修改 SPEC.md、账本、其他 worktree 或全局设置；`SPEC.md` 保持未跟踪。`result.txt` 按任务要求在提交完成后生成，同样保持未跟踪、不提交；二者均不计入 §1 的任何统计。未 push、未合并。
