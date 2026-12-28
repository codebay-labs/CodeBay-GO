# 016 - 超长上下文用量误报与 agy 模型窗口回退

- **日期** 2026-12-28
- **级别** P2
- **领域标签** `acp-lifecycle`、`channels-hub`
- **涉及模块** `internal/bilicontext`、`internal/acpservice`、`internal/app`

## 现象与影响

开启托管代理的成员仍显示接近满窗的红色百分比。部分 agy 请求在模型标称窗口之前即触发输出限额。

## 根因

ACP 报告的客户端历史可能包含代理已折叠的内容。用它计算模型占用会高估压力。受影响的 agy 模型别名未命中代理内置注册表，启动时又未声明窗口，代理回退到 200,000 tokens。同一问题还可能被群内单独关闭代理的设置掩盖。

## 修复

- 在回合完成后按提供方会话 ID 和回合起止时间，只读查询托管代理的 `egress_usage`。取最后一次主请求的输入与输出之和。缓存命中已计入输入，不重复加算。保留 ACP 原值用于增量统计。
- 旧消息只在本机有同会话、同回合样本时补充显示，不修改聊天数据库。新回合缺少样本时标记为 ACP，不以累计历史断言代理已满。
- 通过 `BILI_LAUNCHER_MODEL_WINDOWS` 给已识别的 agy 主模型及工作模型声明 1,048,576。保留显式配置的优先级，不泛化到其他模型。群内单独关闭时在成员详情提示。
- 切换成员代理设置会重置原会话关联与同步游标，不自动覆盖已有群设置。

## 防回归措施

`TestReadTurnsScope` 检查会话、时间范围、工作模型与缓存过滤。`TestAntigravityLauncherWindows` 检查窗口注入和显式覆盖。`TestChannelBiliWindow` 验证历史补读、百分比标签和无样本回退。`TestChannelAutoCompactSkippedForBillionContext` 保证托管路径不会重复压缩。
