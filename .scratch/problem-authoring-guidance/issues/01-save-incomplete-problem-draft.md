# 01: 空白新建并保存未完成的题目草稿

**What to build:** 出题人无需编写 JSON，即可创建私有题目、保存尚未配齐的配置并稍后继续。

**Blocked by:** None (can start immediately)

**Status:** ready-for-agent

- [ ] 新建要求标题和明确选择题型插件及精确版本，不预选列表第一项；题目默认私有，空白新建后直接进入工作台。
- [ ] 客观题题项缺标准答案时，仍可保存并重新打开；显式提交的非法 JSON 或非对象配置仍被拒绝。
- [ ] 保留题目身份、权限、插件版本及草稿并发约束；完整 Schema 校验与插件 ValidateProblem 仍是发布门槛。
