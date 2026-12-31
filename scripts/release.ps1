#Requires -Version 7.3
<#
.SYNOPSIS
查看、演练、发布或核验 Simulsys Alpha。需要 Node.js 24 和已认证的 GitHub CLI。
.DESCRIPTION
status 查看远端 main 与发布运行。preflight 只读检查候选和 Main 推送、主干尖端与版本占用。
verify 只读核验公开预发布、Git 标签、签名与匿名镜像；ZIP 对照 GitHub 上传摘要，不下载整个离线包。
除 status 外须显式指定版本、40 位小写 SHA 和架构（amd64 或单个字符串 amd64,arm64）。

以下三项需要单独授权和指定提交的干净工作树，运行编号保存在 Git 公共目录的 simulsys/release.json。
rehearse 在 main 触发只读候选演练；不会自动发布。publish 要求同一组输入演练成功，触发正式发布。
resume -RunId 仅重跑该次已获授权的失败发布中的失败任务，不另建运行。三者均跟踪原运行。
如中断，请用 status 和 watch-ci.ps1 -RunId 查看原运行。请求结果不明时不要重复触发。
.EXAMPLE
pwsh -File scripts/release.ps1 preflight -Version v0.1.0-alpha.3 -Commit $sha -Platforms 'amd64,arm64'
.EXAMPLE
pwsh -File scripts/release.ps1 rehearse -Version v0.1.0-alpha.3 -Commit $sha -Platforms amd64
.EXAMPLE
pwsh -File scripts/release.ps1 publish -Version v0.1.0-alpha.3 -Commit $sha -Platforms amd64
.EXAMPLE
pwsh -File scripts/release.ps1 resume -Version v0.1.0-alpha.3 -Commit $sha -Platforms amd64 -RunId $failedRun
.EXAMPLE
pwsh -File scripts/release.ps1 verify -Version v0.1.0-alpha.2 -Commit 5a11f29a47e392dfcf08c0ddfcef7fa7fa7e5708 -Platforms 'amd64,arm64'
#>
[CmdletBinding(PositionalBinding = $false)]
param(
    [Parameter(Position = 0)][ValidateSet('status', 'preflight', 'rehearse', 'publish', 'resume', 'verify')]
    [string]$Action = 'status',
    [string]$Version,
    [string]$Commit,
    [string]$Platforms,
    [string]$RunId
)

$ErrorActionPreference = 'Stop'
$PSNativeCommandArgumentPassing = 'Standard'
& node (Join-Path $PSScriptRoot 'distribution/release-cli.mjs') $Action.ToLowerInvariant() $Version $Commit $Platforms $RunId
exit $LASTEXITCODE
