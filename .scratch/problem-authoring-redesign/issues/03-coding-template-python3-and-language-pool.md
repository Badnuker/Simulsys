# 03: 移除待办清单、修正 Python3 标识与常用语言标签池常驻

**What to build:**
彻底移除编排工作台底部的“首次发布待办清单”（FirstPublishChecklist），将出题就绪性指引统一收敛至顶栏紧凑状态徽章与内联实时校验；修正 OI 编程题插件清单与默认配置中与判题节点探测不一致的语言标识（统一为规范的 `python3` / `Python 3`）；在评测配置 Tab 中构建常驻的常用编程语言标签池，出题人取消勾选某种语言时该标签依然保留在候选池中而不会彻底蒸发，同时支持输入自定义语言标识。

**Blocked by:** 01-authoring-problem-list-and-quick-create

**Status:** resolved

- [ ] 彻底移除工作台底部的 `FirstPublishChecklist` 组件及 DOM 挂载，页面空间留给核心编辑区。
- [ ] 依靠工作台顶栏的就绪状态徽章（如 `待修正 (N 项)`、`就绪可发布`）及表单内联错误进行校验指引。
- [ ] 将 `plugins/oi_coding/manifest.json` 与系统内置默认模板中的 `"allowed_languages"` 修正为 `["cpp", "c", "python3"]`。
- [ ] 在 `CodingJudgeTab` 中预设常用语言列表（C++、C、Python 3、Java 等），以常驻标签池形式展示。
- [ ] 出题人取消勾选某种常用语言（如 Python 3）时，仅将其从配置的 `allowed_languages` 数组中移除，标签按钮始终可见并可随时再次勾选，绝不消失。
- [ ] 保留“添加自定义语言”输入框，支持出题人输入非预设语言（如 Rust、Go、Pascal 等）并追加到语言池。
- [ ] 保证中英文语言字典（`zh-CN.ts` 与 `en-US.ts`）针对所有新增/变更标签保持 100% 键对齐。

## Comments

- 已在集成分支实现；语言选择和本地化测试通过。
