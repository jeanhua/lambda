// Lightweight localization for the desktop UI. Chinese is the source locale;
// English translations are keyed by the Chinese source text so any missing
// entry falls back to readable Chinese instead of a blank label.

import { BACKEND_MESSAGES } from './i18n.backend.js';

const STORAGE_KEY = 'lambda.localeMode';
const SUPPORTED = ['zh-CN', 'en'];

const EN = {
  'Git、GitHub CLI 与 Git LFS': 'Git, GitHub CLI and Git LFS',
  'Lambda — 工具链管理器': 'Lambda — Toolchain Manager',
  'Lambda 启动失败': 'Failed to start Lambda',
  'Lambda 将为该系统工具链生成由系统包管理器执行的安装指导命令。': 'Lambda will generate guided install commands for the system package manager.',
  'Lambda 托管': 'Lambda managed',
  'Lambda 托管安装': 'Lambda-managed installations',
  'PATH 目录': 'PATH directories',
  '{eco} 生态': '{eco} ecosystem',
  '{m} 分 {s} 秒': '{m}m {s}s',
  '{name} 在 Lambda 中提供检测与诊断，安装或升级请使用系统包管理器。': '{name} is detected and diagnosed by Lambda; use the system package manager to install or upgrade it.',
  '{name} 检测目录已更新': '{name} scan directories updated',
  '{name} 检测结果': '{name} detection',
  '{n} 个任务执行中': '{n} tasks running',
  '{n} 个任务执行中，点击查看': '{n} tasks running, click to view',
  '{n} 个文件': '{n} files',
  '{n} 个目录': '{n} directories',
  '{n} 分钟前': '{n} minutes ago',
  '{n} 天前': '{n} days ago',
  '{n} 小时前': '{n} hours ago',
  '{n} 条提示': '{n} notices',
  '{n} 秒': '{n}s',
  '{n} 项已修改': '{n} modified',
  '{time}检查': 'Checked {time}',
  '一键优化 ({n})': 'Optimize all ({n})',
  '一键扫描': 'Scan all',
  '上次扫描：{time}': 'Last scan: {time}',
  '上次检查：{time}': 'Last checked: {time}',
  '下载完成后会自动重启应用；支持系统代理与 GitHub 镜像加速。': 'The app restarts automatically after downloading. System proxy and GitHub mirrors are supported.',
  '打开链接失败': 'Failed to open link',
  '下载并更新': 'Download & update',
  '下载并校验官方发行包，安装到指定或 Lambda 受管目录。': 'Download and verify the official package, then install it into the chosen or Lambda managed directory.',
  '下载缓存': 'Download cache',
  '不存在': 'Missing',
  '与 {name} 配合使用的 {eco} 生态工具，可直接切换管理或安装。': '{eco} ecosystem tools used with {name}; switch to manage or install them directly.',
  '与 {name} 配合使用的生态工具，可直接切换管理或安装。': 'Ecosystem tools used with {name}; switch to manage or install them directly.',
  '中风险': 'Medium risk',
  '为所有可自动处理的诊断项生成优化方案（先预览后应用）': 'Create an optimization plan for all auto-fixable findings (preview first)',
  '主导航': 'Primary navigation',
  '主题默认跟随系统，界面语言可随时切换。': 'Theme follows the system by default; interface language can be changed anytime.',
  '交互式工具': 'REPL',
  '仅列出已配置目录的工具链；也可在命令行使用': 'Only toolchains with configured directories are listed. You can also manage them from the CLI with',
  '从官方发布渠道获取 {name} 的可用版本。': 'Fetch available {name} versions from the official release channel.',
  '从左侧列表选择任务以查看执行进度、步骤详情与日志。': 'Select a task on the left to view progress, steps and logs.',
  '从左侧列表选择要管理的工具链配置。': 'Select a toolchain config on the left to manage it.',
  '从文件读取…': 'Read from file…',
  '任务': 'Tasks',
  '任务 ID': 'Task ID',
  '任务与日志': 'Tasks & Logs',
  '任务失败': 'Task failed',
  '任务失败：{title}{detail}': 'Task failed: {title}{detail}',
  '任务完成：{title}': 'Task completed: {title}',
  '任务已取消：{title}': 'Task canceled: {title}',
  '任务已提交：{title}': 'Task submitted: {title}',
  '任务已结束或当前无法取消': 'The task has ended or cannot be canceled',
  '任务已结束或无法取消': 'The task has ended or cannot be canceled',
  '任务记录': 'Task history',
  '任务记录可能已被清理或无法读取。': 'The task record may have been purged or cannot be read.',
  '优化诊断问题': 'Optimize findings',
  '位于应用数据目录，可安全卸载': 'Located in the app data directory; safe to uninstall',
  '低风险': 'Low risk',
  '使用 npm install -g、cargo install 或 go install 安装的工具会显示在这里。': 'Packages installed with npm install -g, cargo install or go install appear here.',
  '使用当前表单的值测试连通性': 'Test connectivity with the current form values',
  '供参考的环境信息': 'Environment reference',
  '依赖与空间': 'Deps & Storage',
  '侧边导航': 'Sidebar navigation',
  '便携模式与测试环境可通过环境变量控制。': 'Portable mode and test environments are controlled by environment variables.',
  '便携模式（LAMBDA_HOME）': 'Portable mode (LAMBDA_HOME)',
  '便携模式，固定使用': 'Portable mode, fixed to',
  '保存中…': 'Saving…',
  '保存到文件…': 'Save to file…',
  '保存失败': 'Save failed',
  '保存文件失败': 'Failed to save file',
  '保存更改': 'Save changes',
  '保存检测目录失败': 'Failed to save scan directories',
  '修改前自动备份': 'Auto backup before changes',
  '修改前自动备份，可随时恢复；导出默认隐藏敏感字段。': 'Automatically backed up before edits and restorable anytime; exports omit sensitive fields by default.',
  '修改数据目录': 'Change data directory',
  '修改数据目录后立即生效，其他已打开窗口刷新后同步。': 'Takes effect immediately; other open windows sync after a refresh.',
  '修改配置': 'Update config',
  '停用': 'Deactivate',
  '健康': 'Healthy',
  '健康诊断': 'Health',
  '先复制并校验缓存，再更新对应工具配置；失败时自动回滚。': 'Copies and verifies the cache, then updates the tool config; rolls back on failure.',
  '全局包': 'Global packages',
  '全选当前列表': 'Select all in current list',
  '全选当前列表中可清理的位置': 'Select all cleanable locations in the current list',
  '全部': 'All',
  '全部 {n}': 'All {n}',
  '全部任务': 'All tasks',
  '共 {total} 个版本': '{total} versions',
  '关闭': 'Close',
  '历史方案（只读）': 'Historical plan (read-only)',
  '该方案来自任务记录，重启后仅可查看，无法再次执行；如需重新执行请生成新的方案。': 'This plan comes from task history and is view-only after a restart; generate a new plan to run it again.',
  '关闭导航': 'Close navigation',
  '其他': 'Other',
  '切换 npm / pnpm / Gradle 镜像源、快照与迁移': 'Manage npm / pnpm / Gradle mirrors, snapshots and migration',
  '切换上方的分类筛选查看其他位置。': 'Switch the category filter above to see other locations.',
  '切换上方的筛选查看其他诊断结果。': 'Switch the filter above to see other findings.',
  '切换上方筛选查看其他任务。': 'Switch the filter above to see other tasks.',
  '切换主题': 'Toggle theme',
  '切换到 {name} 管理或安装': 'Switch to {name} to manage or install',
  '切换到浅色主题': 'Switch to light theme',
  '切换到深色主题': 'Switch to dark theme',
  '切换深色 / 浅色主题': 'Toggle dark / light theme',
  '刚刚': 'Just now',
  '创建时间': 'Created',
  '初始化失败': 'Initialization failed',
  '刷新': 'Refresh',
  '刷新中…': 'Refreshing…',
  '刷新任务详情失败': 'Failed to refresh task details',
  '刷新检测': 'Rescan',
  '刷新检测失败：{message}': 'Rescan failed: {message}',
  '加载任务历史失败': 'Failed to load task history',
  '加载可用版本': 'Load versions',
  '加载失败': 'Failed to load',
  '加载工具链提供者失败': 'Failed to load toolchain providers',
  '加载设置失败': 'Failed to load settings',
  '加载配置目标失败': 'Failed to load config targets',
  '包含敏感字段（令牌、密码等）': 'Include sensitive fields (tokens, passwords, etc.)',
  '包管理器': 'Package manager',
  '匹配 {filtered} / 共 {total} 个版本': '{filtered} of {total} versions matched',
  '升级': 'Upgrade',
  '升级全局包': 'Upgrade global package',
  '卸载': 'Uninstall',
  '卸载全局包': 'Uninstall global package',
  '原始版本': 'Raw version',
  '原路径': 'Original path',
  '参考命令': 'Reference commands',
  '发布于 {date}': 'Released {date}',
  '发布于 {time}': 'Published {time}',
  '发现 {errors} 个错误、{warnings} 个警告': '{errors} errors, {warnings} warnings',
  '发现 {warnings} 个警告': '{warnings} warnings',
  '发现新版本 {version}': 'New version {version} available',
  '发现新版本 {version}，点击前往更新': 'New version {version} available, click to update',
  '发现的工具链安装': 'Detected installations',
  '取消': 'Cancel',
  '取消任务': 'Cancel task',
  '取消任务失败': 'Failed to cancel task',
  '受管': 'Managed',
  '受管工具链': 'Managed toolchains',
  '受管工具链、缓存、状态与任务都保存在数据目录下，修改时可一并迁移现有数据。': 'Managed toolchains, caches, state and tasks live in the data directory; existing data can be migrated when changing it.',
  '可以从下方选择版本安装，或检查 PATH 配置。': 'Pick a version below to install, or check your PATH.',
  '可执行文件': 'Executable',
  '可清理': 'Cleanable',
  '可迁移': 'Relocatable',
  '可通过预设或导入功能应用配置。': 'Apply configuration via presets or import.',
  '同生态相关工具': 'Related ecosystem tools',
  '名称': 'Name',
  '含语言工具链、构建工具与版本控制工具': 'Language toolchains, build tools and version control tools',
  '启用（true）': 'Enabled (true)',
  '复制 JSON': 'Copy JSON',
  '复制 {label} 路径': 'Copy {label} path',
  '复制全部': 'Copy all',
  '复制全部命令': 'Copy all commands',
  '复制命令': 'Copy commands',
  '复制失败，请手动选择文本复制': 'Copy failed; select and copy the text manually',
  '复制日志': 'Copy log',
  '复制日志失败': 'Failed to copy log',
  '复制路径': 'Copy path',
  '外观与关于': 'Appearance & About',
  '外观与语言': 'Appearance & Language',
  '外观主题': 'Theme',
  '大小': 'Size',
  '失败': 'Failed',
  '失败/取消': 'Failed/Canceled',
  '存储位置': 'Storage locations',
  '存储管理': 'Storage',
  '安装': 'Install',
  '安装与升级': 'Install & Upgrade',
  '安装位置': 'Install location',
  '安装前可预览步骤与下载信息。': 'Preview steps and download details before installing.',
  '安装后立即激活': 'Activate after install',
  '安装工具链与工具': 'Install toolchains and tools',
  '安装新版本': 'Install version',
  '安装详情 — {name}': 'Installation details — {name}',
  '定期自动检查新版本，下载校验后自动替换并重启。': 'Periodically checks for updates; downloads, verifies, replaces and restarts automatically.',
  '实时更新': 'Live updates',
  '对话框': 'Dialog',
  '导入配置': 'Import config',
  '导出失败': 'Export failed',
  '导出配置': 'Export config',
  '将缓存目录迁移到其他磁盘或位置': 'Move cache directories to another disk or location',
  '尚未为任何工具链配置手动检测目录。': 'No custom scan directories configured yet.',
  '尚未创建': 'Not created',
  '尚未检查更新': 'Not checked yet',
  '尚未配置工作区根目录。添加后可在“依赖与空间”页发现并清理项目产物。': 'No workspace roots configured. Add one to find and clean project artifacts in Deps & Storage.',
  '尚未配置，可在设置中添加': 'Not configured; add in Settings',
  '工作区': 'Workspace',
  '工作区、数据目录、检测目录与外观': 'Workspace, data directory, scan directories and appearance',
  '工作区根目录': 'Workspace roots',
  '工作区根目录已保存': 'Workspace roots saved',
  '工具': 'Tools',
  '工具 {n}': 'Tools {n}',
  '工具链': 'Toolchains',
  '工具链与工具': 'Toolchains & Tools',
  '工具链与开发工具': 'Toolchains & Dev Tools',
  '工具链与构建工具': 'Toolchains & Build Tools',
  '工具链提供者': 'Toolchain provider',
  '工具链检测结果': 'Toolchain detection results',
  '工具链管理器': 'Toolchain manager',
  '工具链管理器 · 检测、安装、配置与清理': 'Toolchain manager · detect, install, configure and clean',
  '已保存到 {path}': 'Saved to {path}',
  '已修改': 'Modified',
  '已取消': 'Canceled',
  '已取消保存': 'Save canceled',
  '已取消选择': 'Selection canceled',
  '已复制任务日志': 'Task log copied',
  '已复制全部命令': 'All commands copied',
  '已复制到剪贴板': 'Copied to clipboard',
  '已复制命令': 'Commands copied',
  '已复制导出内容': 'Export copied',
  '已复制路径': 'Path copied',
  '已安装': 'Installed',
  '已完成': 'Completed',
  '已就绪': 'Ready',
  '已是最新': 'Up to date',
  '已是最新版本': 'You are on the latest version',
  '已检测到': 'Detected',
  '已检测到安装': 'Installation detected',
  '已检测到的工具': 'Detected tools',
  '已请求取消任务': 'Cancellation requested',
  '已请求取消任务，正在等待任务停止…': 'Cancellation requested, waiting for the task to stop…',
  '已读取文件内容': 'File loaded',
  '留空使用默认目录：{path}': 'Leave blank to use the default directory: {path}',
  '可选：指定安装根目录，版本会安装在该目录下的子目录中；留空则安装到 Lambda 托管目录。': 'Optional: choose an installation root; versions are installed in subdirectories under it. Leave blank to use the Lambda managed directory.',
  '选择安装目录': 'Choose install directory',
  '已选 {n} 项，共': '{n} selected, total',
  '已选择': 'Selected',
  '已配置的检测目录': 'Configured scan directories',
  '常见目录': 'Common directories',
  '平台': 'Platform',
  '应用方案': 'Apply plan',
  '应用方案失败': 'Failed to apply plan',
  '应用标识': 'App ID',
  '建议优化': 'Suggested',
  '建议检查并修复': 'Check and fix',
  '建议：{text}': 'Suggestion: {text}',
  '开始时间': 'Started',
  '开源许可证': 'License',
  '当前 {version}': 'Current {version}',
  '当前为开发版本，不参与自动更新检查。': 'This is a development build and does not check for updates.',
  '当前值来源': 'Value source',
  '当前工具链环境与配置检查正常。': 'Toolchain environment and configuration look good.',
  '当前平台：{platform}': 'Platform: {platform}',
  '当前没有可迁移的缓存位置': 'No relocatable cache locations',
  '当前版本 {version}': 'Current version {version}',
  '当前状态': 'Current status',
  '当前生效': 'Active',
  '当前生效的配置、数据、缓存与任务路径。': 'Active config, data, cache and task paths.',
  '当前由 LAMBDA_HOME 启用便携模式，数据目录固定在便携根目录内。': 'Portable mode is enabled by LAMBDA_HOME; the data directory is fixed inside the portable root.',
  '当前预设：{name}': 'Active preset: {name}',
  '当时文件不存在': 'File did not exist',
  '彻底删除': 'Delete permanently',
  '必填': 'Required',
  '快捷操作': 'Quick actions',
  '总计': 'Total',
  '恢复': 'Restore',
  '恢复配置快照': 'Restore config snapshot',
  '恢复隔离项': 'Restore quarantined item',
  '成功': 'Success',
  '我已阅读以上步骤，了解此操作可能不可撤销，仍要执行': 'I have read the steps above and understand this action may be irreversible',
  '手动优化 · 仅提供参考命令': 'Manual · reference commands only',
  '手动执行': 'Manual',
  '打包工具': 'Packager',
  '打开导航': 'Open navigation',
  '执行中': 'Running',
  '执行失败：{message}': 'Execution failed: {message}',
  '执行安装、升级、配置修改或清理操作后会在这里生成任务记录。': 'Tasks created by installs, upgrades, config edits and cleanups appear here.',
  '执行安装、升级、配置修改或清理操作后会在这里留下任务记录与日志。': 'Tasks created by installs, upgrades, config edits and cleanups appear here.',
  '执行方案': 'Run plan',
  '执行日志': 'Logs',
  '执行步骤': 'Steps',
  '扫描中…': 'Scanning…',
  '扫描于 {time}': 'Scanned {time}',
  '扫描失败': 'Scan failed',
  '扫描存储占用失败': 'Failed to scan storage usage',
  '扫描提示': 'Scan notices',
  '扫描耗时 {duration} · {time}': 'Scan took {duration} · {time}',
  '推荐': 'Recommended',
  '提示': 'Notice',
  '提示 {n}': 'Notices {n}',
  '搜索可用版本': 'Search available versions',
  '搜索工具链与构建工具': 'Search toolchains and build tools',
  '搜索工具链或工具…': 'Search toolchains or tools…',
  '搜索版本（如 21、lts、最新、2024-10）': 'Search versions (e.g. 21, lts, latest, 2024-10)',
  '搜索配置目标': 'Search config targets',
  '搜索配置目标…': 'Search config targets…',
  '操作': 'Actions',
  '操作失败': 'Action failed',
  '操作类型': 'Operation',
  '支持 Maven、Gradle、CMake、vcpkg、Git、GitHub CLI、Git LFS 等': 'Supports Maven, Gradle, CMake, vcpkg, Git, GitHub CLI, Git LFS and more',
  '支持读取导出的 lambda-config-export.json 文本文件': 'Reads exported lambda-config-export.json text files',
  '收起版本列表': 'Collapse versions',
  '敏感': 'Sensitive',
  '敏感值默认留空。': 'Sensitive values are omitted by default.',
  '数据目录': 'Data directory',
  '新版本 {version}': 'New version {version}',
  '新的缓存目录绝对路径，例如 D:\\lambda-cache\\npm': 'Absolute path for the new cache directory, e.g. D:\\lambda-cache\\npm',
  '新目录需为空或尚不存在。迁移会复制数据并更新激活环境变量，执行前可预览方案。': 'The new directory must be empty or not exist. Migration copies data and updates activation variables, with a preview before execution.',
  '方案 ID': 'Plan ID',
  '方案预览': 'Plan preview',
  '无法读取方案': 'Cannot load plan',
  '无法连接': 'Unreachable',
  '显示': 'Show',
  '显示 / 隐藏': 'Show / hide',
  '显示全部 {n} 个匹配版本': 'Show all {n} matching versions',
  '显示全部 {n} 个版本': 'Show all {n} versions',
  '显示或隐藏敏感字段': 'Show or hide sensitive field',
  '暂无可保存的导出内容': 'Nothing to save',
  '暂无可复制的导出内容': 'Nothing to copy',
  '暂无快照': 'No snapshots',
  '暂无日志输出': 'No log output',
  '更新应用': 'Update app',
  '更新检查': 'Updates',
  '最大化': 'Maximize',
  '最小化': 'Minimize',
  '最新': 'Latest',
  '最新 {version}': 'Latest {version}',
  '最新版本 {version}': 'Latest version {version}',
  '最近一次扫描失败，显示的是上次结果': 'The latest scan failed; showing previous results',
  '最近一次诊断失败，显示的是上次结果': 'The latest diagnosis failed; showing previous results',
  '最近任务': 'Recent tasks',
  '有新版本': 'Update available',
  '有未保存的更改': 'Unsaved changes',
  '未列出的字段与注释会原样保留。': 'Unlisted fields and comments are preserved.',
  '未发现任何问题': 'No issues found',
  '未发现全局安装的工具包': 'No global packages found',
  '未发现错误或警告': 'No errors or warnings',
  '未找到': 'Not found',
  '未找到提供者 {name}': 'Provider {name} not found',
  '未找到该任务': 'Task not found',
  '未收到有效的执行方案': 'No valid plan received',
  '未检测到': 'Not detected',
  '未检测到 {name} 安装': 'No {name} installation detected',
  '未检测到安装': 'No installation detected',
  '未激活': 'Inactive',
  '未知': 'Unknown',
  '未知版本': 'Unknown version',
  '未知错误': 'Unknown error',
  '未获取到工具链提供者列表。': 'Toolchain provider list unavailable.',
  '未设置': 'Not set',
  '未设置（留空保持不变）': 'Not set (leave blank to keep)',
  '未配置 PATH、GOROOT、JAVA_HOME 等环境变量时，也会扫描这些目录来发现工具链。': 'These directories are also scanned when PATH, GOROOT, JAVA_HOME and similar variables are not set.',
  '本机工具链、构建工具与运行状态一览': 'Local toolchains, build tools and runtime status at a glance',
  '来源': 'Source',
  '构建与包管理工具': 'Build & package tools',
  '构建工具': 'Build tool',
  '构建工具与包管理器': 'Build tools & package managers',
  '构建提交': 'Commit',
  '构建时间': 'Built',
  '查看命令': 'View commands',
  '查看执行中的任务、历史记录与日志': 'Running tasks, history and logs',
  '查看方案': 'View plan',
  '查看缓存占用、清理与迁移、管理全局包与隔离区': 'Cache usage, cleanup, relocation, global packages and quarantine',
  '格式化工具': 'Formatter',
  '检查 PATH 与环境变量': 'Inspect PATH and environment variables',
  '检查 PATH、环境变量与工具链配置': 'Inspect PATH, environment variables and toolchain config',
  '检查中…': 'Checking…',
  '检查失败': 'Check failed',
  '检查更新': 'Check for updates',
  '检查更新失败': 'Failed to check for updates',
  '检测': 'Detect',
  '检测、安装、升级与激活语言工具链和构建工具': 'Detect, install, upgrade and activate language toolchains and build tools',
  '检测到 npm、pnpm、Gradle、Cargo、Go 等工具后，会自动列出可用配置。': 'Available configs appear automatically once npm, pnpm, Gradle, Cargo, Go and similar tools are detected.',
  '检测到的工具链会提供缓存与全局包目录；可在“设置”中添加工作区根目录以扫描项目产物。': 'Detected toolchains provide cache and global package directories; add workspace roots in Settings to scan project artifacts.',
  '检测失败': 'Detection failed',
  '检测异常': 'Needs attention',
  '检测提示': 'Detection notices',
  '检测正常': 'Detected',
  '检测目录': 'Scan directories',
  '概览': 'Overview',
  '正在加载…': 'Loading…',
  '正在加载工具链提供者…': 'Loading toolchain providers…',
  '正在加载日志…': 'Loading log…',
  '正在加载设置…': 'Loading settings…',
  '正在加载配置目标…': 'Loading config targets…',
  '正在执行…': 'Running…',
  '正在扫描…': 'Scanning…',
  '正在提交…': 'Submitting…',
  '正在检查可用更新…': 'Checking for updates…',
  '正在检测 {name}…': 'Detecting {name}…',
  '正在检测本机工具链…': 'Detecting local toolchains…',
  '正在生成导出内容…': 'Generating export…',
  '正在生成方案…': 'Generating plan…',
  '正在统计缓存与依赖占用…': 'Measuring cache and dependency usage…',
  '正在获取可用版本…': 'Fetching available versions…',
  '正在读取任务详情…': 'Loading task details…',
  '正在读取配置状态…': 'Loading config state…',
  '正在读取隔离区…': 'Loading quarantine…',
  '正在运行健康诊断…': 'Running health check…',
  '此方案可能删除文件或移除无法自动恢复的数据。': 'This plan may delete files or remove data that cannot be restored automatically.',
  '此方案没有命令可复制': 'This plan has no commands to copy',
  '步骤': 'Steps',
  '每次修改前自动备份，可随时恢复。': 'Backed up before every change; restore anytime.',
  '永久删除': 'Delete permanently',
  '没有匹配的工具': 'No matching tools',
  '没有匹配的版本': 'No matching versions',
  '没有匹配的配置目标': 'No matching config targets',
  '没有发现可管理的存储位置': 'No storage locations found',
  '没有可用的版本': 'No versions available',
  '没有可用的版本列表': 'No version list available',
  '没有可管理的配置目标': 'No config targets to manage',
  '没有可迁移的缓存位置': 'No relocatable cache locations',
  '没有找到与“{query}”匹配的提供者，试试名称、生态（如 java、cpp、git）或“构建”。': 'No providers match “{query}”. Try a name, ecosystem (e.g. java, cpp, git) or “build”.',
  '没有找到与“{query}”匹配的版本。可尝试版本号、LTS、最新、预发布或发布日期。': 'No versions match “{query}”. Try a version number, LTS, latest, prerelease or release date.',
  '没有找到与“{query}”匹配的配置，试试工具名或配置项（如 registry、mirror）。': 'No configs match “{query}”. Try a tool name or setting (e.g. registry, mirror).',
  '没有警告': 'No warnings',
  '没有错误': 'No errors',
  '注册表': 'Registry',
  '注意事项': 'Notes',
  '浅色': 'Light',
  '测试中…': 'Testing…',
  '测试连通性': 'Test connection',
  '浏览…': 'Browse…',
  '深色': 'Dark',
  '添加': 'Add',
  '添加检测目录': 'Add scan directory',
  '清理存储': 'Clean storage',
  '清理所选': 'Clean selected',
  '清理的内容暂存于此，可恢复原位置或彻底删除。': 'Cleaned items are kept here; restore them or delete permanently.',
  '清理缓存、迁移与全局包': 'Clean caches, relocate storage and manage global packages',
  '清空搜索': 'Clear search',
  '激活': 'Activate',
  '激活中': 'Active',
  '激活信息': 'Activation',
  '点击“检查更新”查询各工具链是否有新版本可用。': 'Click “Check for updates” to see whether newer toolchain versions are available.',
  '点击切换并管理该工具': 'Click to manage this tool',
  '点击查看任务详情': 'Click to open task details',
  '点击预设可预览更改，应用前自动备份。': 'Click a preset to preview changes; the current config is backed up first.',
  '版本': 'Version',
  '版本与运行平台': 'Version and platform',
  '版本列表': 'Versions',
  '版本控制与 Git 工具': 'Version control & Git tools',
  '特性': 'Features',
  '状态': 'Status',
  '状态文件': 'State file',
  '环境变量': 'Environment variables',
  '环境状态': 'Environment',
  '生成优化方案…': 'Generating plan…',
  '生成优化方案失败': 'Failed to generate optimization plan',
  '生成修改方案': 'Generate change plan',
  '生成删除方案失败': 'Failed to generate delete plan',
  '生成升级方案失败': 'Failed to generate upgrade plan',
  '生成卸载方案失败': 'Failed to generate uninstall plan',
  '生成可预览的优化方案': 'Create a previewable optimization plan',
  '生成安装方案': 'Generate install plan',
  '生成导入方案': 'Generate import plan',
  '生成导入方案失败': 'Failed to generate import plan',
  '生成恢复方案失败': 'Failed to generate restore plan',
  '生成手动执行命令的方案': 'Create a plan with manual commands',
  '生成数据目录修改方案失败': 'Failed to generate data directory plan',
  '生成方案中…': 'Generating plan…',
  '生成方案失败': 'Failed to generate plan',
  '生成更新方案失败': 'Failed to generate update plan',
  '生成清理方案失败': 'Failed to generate cleanup plan',
  '生成迁移方案': 'Generate migration plan',
  '生成迁移方案失败': 'Failed to generate migration plan',
  '界面语言': 'Language',
  '目录不存在': 'Directory does not exist',
  '目录位置': 'Directories',
  '目录必须为已存在的绝对路径，按 Enter 可直接添加。': 'Must be an existing absolute path; press Enter to add.',
  '目录必须存在且为绝对路径，每个工具链最多 50 个；保存后自动去重。': 'Directories must exist and be absolute; up to 50 per toolchain, deduplicated on save.',
  '目标目录': 'Destination',
  '直接删除文件，无法恢复': 'Delete files directly; cannot be undone',
  '相关工具': 'Related tools',
  '相关工具 {n} 个，含系统安装与 Lambda 托管': '{n} related tools, including system and Lambda-managed installs',
  '破坏性操作': 'Destructive action',
  '确认': 'Confirm',
  '确认执行': 'Confirm & run',
  '禁用（false）': 'Disabled (false)',
  '移入隔离区': 'Quarantine',
  '移动到 Lambda 隔离区，可随时恢复': 'Move to Lambda quarantine; can be restored',
  '移除 {name} 检测目录 {path}': 'Remove {name} scan directory {path}',
  '移除 {path}': 'Remove {path}',
  '移除激活': 'Deactivate',
  '移除目录': 'Remove directory',
  '窗口控制': 'Window controls',
  '立即优化': 'Optimize now',
  '等待中': 'Pending',
  '等待开始…': 'Waiting to start…',
  '管理 npm、pnpm、Gradle、Cargo、Go 等工具的镜像与参数': 'Manage mirrors and settings for npm, pnpm, Gradle, Cargo, Go and more',
  '管理 {name}': 'Manage {name}',
  '管理。': '.',
  '管理全部': 'Manage all',
  '管理器': 'Manager',
  '类型': 'Type',
  '粘贴或读取之前导出的配置 JSON，导入前可先预览方案。': 'Paste or load an exported config JSON; preview the plan before importing.',
  '系统目录': 'System directories',
  '结束时间': 'Finished',
  '缓存': 'Cache',
  '缓存 {n}': 'Cache {n}',
  '缓存目录': 'Cache directory',
  '编译器': 'Compiler',
  '缺少导入内容': 'No import content',
  '缺少目标目录': 'Missing destination',
  '自动优化 · 先预览后应用': 'Auto · preview before apply',
  '自定义': 'Custom',
  '自定义参数': 'Custom settings',
  '自定义目录': 'Custom directory',
  '获取版本列表失败': 'Failed to fetch versions',
  '要迁移的缓存': 'Cache to relocate',
  '覆盖用户主目录，便于测试或隔离环境。': 'Override the user home directory for tests or isolated environments.',
  '警告': 'Warning',
  '警告 {n}': 'Warnings {n}',
  '设置与关于': 'Settings & About',
  '设置分类': 'Settings sections',
  '诊断': 'Diagnose',
  '诊断中…': 'Diagnosing…',
  '诊断只读取环境信息，优化前会先展示方案。': 'Diagnosis only reads environment info; an optimization plan is shown before applying.',
  '诊断失败': 'Diagnosis failed',
  '诊断时间：{time}': 'Checked {time}',
  '诊断结果': 'Results',
  '该任务暂无日志': 'No logs for this task',
  '该位置不支持清理': 'This location cannot be cleaned',
  '该分类下没有任务': 'No tasks in this category',
  '该分类下没有存储位置': 'No storage locations in this category',
  '该分类下没有问题': 'No findings in this category',
  '该生态的包管理器、编译器或构建工具。': 'Package managers, compilers and build tools in this ecosystem.',
  '该目录已在工作区列表中': 'This directory is already in the workspace list',
  '该配置目标没有可编辑的字段': 'This config target has no editable fields',
  '详情': 'Details',
  '详细信息': 'Details',
  '语言工具链': 'Language toolchains',
  '语言运行时与 SDK': 'Language runtimes and SDKs',
  '说明': 'Notes',
  '请先粘贴配置 JSON 或从文件读取。': 'Paste config JSON or read a file first.',
  '请先选择要安装的版本': 'Select a version to install first',
  '请填写或选择目标目录。': 'Enter or choose a destination.',
  '请复制下方命令并在终端中手动执行。': 'Copy the commands below and run them in a terminal.',
  '请确认': 'Confirm',
  '请稍后重试，或检查网络连接。': 'Try again later or check your network connection.',
  '请输入或选择一个目录路径': 'Enter or choose a directory path',
  '请输入或选择新的数据目录': 'Enter or choose a new data directory',
  '请输入绝对路径，不能位于 Lambda 数据目录或原缓存目录内。': 'Enter an absolute path outside the Lambda data directory and the original cache.',
  '请选择一个配置目标': 'Select a config target',
  '读取中…': 'Loading…',
  '读取任务详情失败': 'Failed to load task details',
  '读取快照失败': 'Failed to load snapshots',
  '读取文件失败': 'Failed to read file',
  '读取配置失败': 'Failed to load config',
  '读取隔离区失败': 'Failed to load quarantine',
  '跟随系统': 'Follow system',
  '路径': 'Path',
  '软件更新': 'Software Update',
  '输入 {name} 的目录绝对路径，例如 D:\\Python312 或 /opt/go': 'Absolute path for {name}, e.g. D:\\Python312 or /opt/go',
  '输入新的数据目录绝对路径': 'Absolute path for the new data directory',
  '输入目录绝对路径，例如 D:\\projects 或 /home/me/code': 'Absolute directory path, e.g. D:\\projects or /home/me/code',
  '迁移': 'Relocate',
  '迁移成功后删除旧目录': 'Delete the old directory after migration',
  '迁移成功后删除旧目录（不可恢复）': 'Delete the old directory after migration (irreversible)',
  '迁移现有数据到新目录（推荐）': 'Migrate existing data to the new directory (recommended)',
  '迁移缓存': 'Relocate cache',
  '迁移缓存位置': 'Relocate cache',
  '运行时': 'Runtime',
  '运行环境': 'Runtime',
  '还原': 'Restore',
  '还有 {n} 个任务执行中，点击查看全部': '{n} more tasks running, click to view all',
  '还没有任务': 'No tasks yet',
  '还没有任务记录': 'No task history yet',
  '连接正常': 'Connected',
  '连通性测试失败': 'Connectivity test failed',
  '选择 {name}': 'Select {name}',
  '选择 {name} 检测目录': 'Choose {name} scan directory',
  '选择“移入隔离区”清理存储位置后，可在这里恢复或彻底删除。': 'Items cleaned with “Quarantine” appear here; restore them or delete permanently.',
  '选择一个任务': 'Select a task',
  '选择中…': 'Choosing…',
  '选择以清理': 'Select to clean',
  '选择工作区根目录': 'Choose workspace root',
  '选择工具链': 'Select toolchain',
  '选择新的 Lambda 数据目录': 'Choose new Lambda data directory',
  '选择新的缓存目录': 'Choose new cache directory',
  '选择目录…': 'Choose directory…',
  '选择目录失败': 'Failed to choose directory',
  '选择配置导出文件': 'Choose config export file',
  '通过 npm、cargo、go 全局安装的工具包，由原生包管理器升级或卸载。': 'Global packages installed via npm, cargo or go; upgraded or removed by the native package manager.',
  '部分工具可直接在 Lambda 中管理。': 'Some tools can be managed directly in Lambda.',
  '部分数据加载失败': 'Some data failed to load',
  '部分设置加载失败': 'Some settings failed to load',
  '配置快照': 'Config snapshots',
  '配置文件已存在': 'Config file exists',
  '配置目录': 'Config directory',
  '配置目标': 'Config targets',
  '配置管理': 'Config',
  '重新加载设置': 'Reload settings',
  '重新扫描': 'Rescan',
  '重新运行诊断': 'Run diagnosis again',
  '重置': 'Reset',
  '重置修改': 'Reset changes',
  '重试': 'Retry',
  '错误': 'Error',
  '错误 {n}': 'Errors {n}',
  '镜像与配置': 'Mirrors & Config',
  '镜像预设': 'Mirror presets',
  '隐藏': 'Hide',
  '隔离于 {path}': 'Quarantined to {path}',
  '隔离区': 'Quarantine',
  '隔离区为空': 'Quarantine is empty',
  '隔离时间': 'Quarantined',
  '需关注': 'Attention',
  '需要尽快处理': 'Action needed',
  '需要手动执行': 'Manual action',
  '需要管理员权限': 'Requires administrator',
  '需要重启终端/应用': 'Restart terminal/app',
  '页面 {id} 不存在': 'Page {id} not found',
  '页面加载失败': 'Failed to load page',
  '项目产物': 'Project artifacts',
  '项目产物 {n}': 'Artifacts {n}',
  '项目产物只会在这些目录内扫描，清理前会先预览方案。': 'Project artifacts are scanned only in these directories; a plan is shown before cleanup.',
  '项目产物只在工作区根目录内扫描。移入隔离区可随时恢复，永久删除不可撤销。': 'Project artifacts are scanned only in workspace roots. Quarantine is restorable; permanent deletion is irreversible.',
  '项目产物扫描范围': 'Project artifact scan scope',
  '预发布': 'Prerelease',
  '预计下载': 'Download size',
  '预计占用磁盘': 'Disk usage',
  '首次修改该配置时会自动创建备份。': 'A backup is created automatically before the first change.',
  '高风险': 'High risk',
  '默认保留旧目录；勾选后会删除旧缓存。': 'The old directory is kept by default; check to delete it after migration.',
  '默认数据目录：': 'Default data directory: ',
  '默认目录': 'Default directory',
  '（不可恢复）': ' (irreversible)',
  '（推荐，可恢复）': ' (recommended, restorable)',
  '（清空输入框或填写默认目录可恢复默认）': ' (clear or enter the default path to restore default)',
  '配置': 'Configure',
  '在配置页查看 Go 环境配置': 'View Go environment settings in Config',
  '配置 {key}': 'Configure {key}',
  '配置会通过 go env -w/-u 写入 GOENV 文件；如检测到同名环境变量，会同步更新当前用户环境变量（不修改系统级配置）。': 'Changes are written to the GOENV file via go env -w/-u; if a matching environment variable overrides it, the current user environment variable is updated too (system-level settings are untouched).',
  '清空以恢复默认值': 'Clear to restore the default',
  '清空': 'Clear',
  '当前值：{value}': 'Current value: {value}',
  '生成配置方案': 'Generate config plan',
  '选择新的目录': 'Choose new directory',
  '请填写配置值。': 'Enter a configuration value.',
  '缺少配置值': 'Missing configuration value',
  '生成配置方案失败': 'Failed to generate config plan',
  '迁移 {key}': 'Relocate {key}',
  '先复制目录并校验，再更新 go env 配置；失败时自动回滚并清理新位置副本。': 'The directory is copied and verified first, then go env is updated; on failure the original config is restored and the new copy is cleaned up.',
  '当前目录': 'Current directory',
  '新的目录绝对路径，例如 /opt/go': 'Absolute path for the new directory, e.g. /opt/go',
  '默认保留旧目录；勾选后会删除旧目录。': 'The old directory is kept by default; check to delete it after migration.',
  '逗号分隔的模块代理列表，以 direct 或 off 结尾。': 'Comma-separated module proxy list ending with direct or off.',
  '校验数据库地址，填写 off 可关闭校验（不推荐）。': 'Checksum database address; set to off to disable verification (not recommended).',
  'Go 工作区根目录，可填写多个绝对路径；留空恢复默认 ~/go。': 'Go workspace root; multiple absolute paths are allowed; leave empty to restore the default ~/go.',
  'go install 生成的工具二进制目录；留空使用 GOPATH/bin。': 'Directory for binaries installed by go install; leave empty to use GOPATH/bin.',
  'Go 构建缓存目录；填写 off 可关闭构建缓存，留空恢复默认。': 'Go build cache directory; set to off to disable it, or leave empty to restore the default.',
  'Go 模块下载缓存目录；留空使用 GOPATH/pkg/mod。': 'Go module download cache directory; leave empty to use GOPATH/pkg/mod.',
  '将复制目录并更新 go env 中对应的路径；检测到环境变量覆盖时会同步更新当前用户环境变量。': 'The directory is copied and the matching go env path is updated; if an environment variable overrides it, the current user environment variable is updated too.',
  '将迁移整个 GOPATH 目录，并同步更新位于旧 GOPATH 内的 GOMODCACHE、GOCACHE、GOBIN（如适用）。': 'Relocates the whole GOPATH directory and updates GOMODCACHE, GOCACHE and GOBIN under the old GOPATH when applicable.',
  '.NET 安装根目录；若该变量由已激活工具链管理，需先移除激活。': '.NET installation root; remove the activation first if this variable is managed by an activated toolchain.',
  'Cargo 主目录；留空恢复默认 ~/.cargo。若该变量由已激活工具链管理，需先移除激活。': 'Cargo home directory; leave blank to restore the default ~/.cargo. Remove the activation first if this variable is managed by an activated toolchain.',
  'JDK 安装目录；若该变量由已激活工具链管理，需先移除激活。': 'JDK installation directory; remove the activation first if this variable is managed by an activated toolchain.',
  'Maven 本地仓库': 'Maven local repository',
  'Maven 本地仓库目录': 'Maven local repository directory',
  'Maven 本地仓库绝对路径；留空恢复默认 ~/.m2/repository。': 'Absolute path to the Maven local repository; leave blank to restore the default ~/.m2/repository.',
  'NuGet HTTP 响应缓存目录；留空恢复默认缓存位置。': 'NuGet HTTP response cache directory; leave blank to restore the default cache location.',
  'NuGet HTTP 缓存': 'NuGet HTTP cache',
  'NuGet 全局包目录；留空恢复默认 ~/.nuget/packages。': 'NuGet global packages directory; leave blank to restore the default ~/.nuget/packages.',
  'NuGet 全局包缓存': 'NuGet global packages cache',
  'Python 安装根目录；若该变量由已激活工具链管理，需先移除激活。': 'Python installation root; remove the activation first if this variable is managed by an activated toolchain.',
  'Rustup 主目录；留空恢复默认 ~/.rustup。若该变量由已激活工具链管理，需先移除激活。': 'Rustup home directory; leave blank to restore the default ~/.rustup. Remove the activation first if this variable is managed by an activated toolchain.',
  'npm install -g 安装全局包的目标目录；留空使用 npm 默认值。': 'Target directory for global packages installed with npm install -g; leave blank to use the npm default.',
  'npm 下载缓存目录；留空使用 npm 默认值。': 'npm download cache directory; leave blank to use the npm default.',
  'npm 全局安装目录（prefix）': 'npm global prefix',
  'npm 缓存目录（cache）': 'npm cache directory',
  'pip 缓存': 'pip cache',
  'uv 缓存': 'uv cache',
  'uv 缓存目录；留空恢复默认缓存位置。': 'uv cache directory; leave blank to restore the default cache location.',
  '将复制 uv 缓存目录并更新当前用户环境变量 UV_CACHE_DIR。': 'Copies the uv cache directory and updates the current user UV_CACHE_DIR variable.',
  'pip 缓存目录；留空恢复默认缓存位置。': 'pip cache directory; leave blank to restore the default cache location.',
  'rustup 默认使用的工具链名称（如 stable、beta、nightly 或完整工具链名）；留空表示移除该项。': 'Default rustup toolchain name (such as stable, beta, nightly or a full toolchain name); leave blank to remove this setting.',
  '修改会写入对应的配置文件并自动创建快照；其他配置项保持不变。': 'The change is written to the corresponding configuration file with an automatic snapshot; other settings stay unchanged.',
  '先复制目录并校验，再更新 .npmrc 配置；失败时自动回滚并清理新位置副本。': 'Copies and verifies the directory, then updates the .npmrc configuration; rolls back and cleans up the new copy on failure.',
  '先复制目录并校验，再更新 Maven settings.xml 的 localRepository；失败时自动回滚、恢复原配置并清理新位置副本。': 'Copies and verifies the directory, then updates localRepository in Maven settings.xml; rolls back, restores the original configuration and cleans up the new copy on failure.',
  '先复制目录并校验，再更新当前用户环境变量并同步已激活工具链路径；失败时自动回滚并清理新位置副本。': 'Copies and verifies the directory, then updates the current user environment variable and activated toolchain paths; rolls back and cleans up the new copy on failure.',
  '先复制目录并校验，再更新当前用户环境变量；失败时自动回滚并清理新位置副本。': 'Copies and verifies the directory, then updates the current user environment variable; rolls back and cleans up the new copy on failure.',
  '在工具链详情页配置 {key}': 'Configure {key} from the toolchain details page',
  '将复制 Cargo 主目录并更新当前用户环境变量 CARGO_HOME，同时同步已激活 Rust 工具链中的路径。': 'Copies the Cargo home, updates the current user CARGO_HOME variable and rewrites paths in activated Rust toolchains.',
  '将复制 Maven 本地仓库目录并更新用户 settings.xml 中的 localRepository 配置。': 'Copies the Maven local repository and updates localRepository in the user settings.xml.',
  '将复制 NuGet HTTP 缓存并更新当前用户环境变量 NUGET_HTTP_CACHE_PATH。': 'Copies the NuGet HTTP cache and updates the current user NUGET_HTTP_CACHE_PATH variable.',
  '将复制 NuGet 全局包缓存并更新当前用户环境变量 NUGET_PACKAGES。': 'Copies the NuGet global packages cache and updates the current user NUGET_PACKAGES variable.',
  '将复制 Rustup 主目录并更新当前用户环境变量 RUSTUP_HOME，同时同步已激活 Rust 工具链中的路径。': 'Copies the Rustup home, updates the current user RUSTUP_HOME variable and rewrites paths in activated Rust toolchains.',
  '将复制 npm 全局安装目录并更新用户 .npmrc 的 prefix 配置；如 PATH 中手动包含旧目录，请在迁移后同步更新。': 'Copies the npm global prefix and updates prefix in the user .npmrc; if PATH manually includes the old directory, update it after migration.',
  '将复制 npm 缓存目录并更新用户 .npmrc 的 cache 配置。': 'Copies the npm cache directory and updates cache in the user .npmrc.',
  '将复制 pip 缓存目录并更新当前用户环境变量 PIP_CACHE_DIR。': 'Copies the pip cache directory and updates the current user PIP_CACHE_DIR variable.',
  '工具安装目录；留空将移除该用户环境变量。': 'Tool installation directory; leave blank to remove this user environment variable.',
  '新的目录绝对路径，例如 /opt/tool': 'Absolute path for the new directory, for example /opt/tool',
  '选择目录': 'Choose directory',
  '配置 {label}': 'Configure {label}',
  '配置会写入当前用户环境变量（不修改系统级配置）；已打开的终端需要重新启动才能生效。': 'The configuration is written to a current-user environment variable (system-level settings are not modified); open terminals must be restarted to take effect.',
  '默认工具链': 'Default toolchain',
  '；': '; ',
  '/opt/go-cache 或 off': '/opt/go-cache or off',
  '：': ': ',
  '。': '.',
  '{name}（{id}）': '{name} ({id})',
  '{name}（{provider}）— {size}': '{name} ({provider}) — {size}',
  '{action}（{n}）': '{action} ({n})',
  "通过 npm、cargo、go、pub、uv、pip 全局安装的工具包，由原生包管理器升级或卸载。": "Global packages installed via npm, cargo, go, pub, uv or pip; upgraded or removed by the native package manager.",
  "使用 npm install -g、cargo install、go install、dart pub global activate、uv tool install 或 pip install 安装的工具会显示在这里。": "Tools installed with npm install -g, cargo install, go install, dart pub global activate, uv tool install or pip install appear here.",
  '新的缓存目录绝对路径，例如 D:\\\\lambda-cache\\\\npm': 'Absolute path for the new cache directory, e.g. D:\\\\lambda-cache\\\\npm',
  '{n} 处位置': '{n} locations',
  '{n} 个包': '{n} packages',
  '{n} 项 · {size}': '{n} items · {size}',
  '{n} 个包 · {size}': '{n} packages · {size}',
  '分类': 'Category',
  '正在统计存储与全局包…': 'Measuring storage and global packages…',
  '该分类下没有全局包': 'No global packages in this category',
  '切换上方的分类筛选查看其他全局包。': 'Switch the category filter above to see other global packages.',
  "pub 缓存目录；留空恢复默认缓存位置。": "pub cache directory; leave empty to restore the default cache location.",
  "pub 缓存": "pub cache",
  "将复制 pub 缓存目录并更新当前用户环境变量 PUB_CACHE。": "Copies the pub cache directory and updates the current user environment variable PUB_CACHE.",
  "Flutter SDK 安装根目录；若该变量由已激活工具链管理，需先移除激活。": "Flutter SDK installation root directory; if this variable is managed by an activated toolchain, deactivate it first.",
  '转入托管': 'Adopt into Lambda',
  '将 {name} 转入 Lambda 托管': 'Adopt {name} into Lambda managed storage',
  '会先将原安装目录完整复制到 Lambda 托管目录并校验，成功后再登记为受管安装；默认保留原目录。': 'Copies the original installation into Lambda managed storage and verifies it before registering it as managed; the original directory is kept by default.',
  '原安装目录': 'Original installation directory',
  '转入完成后激活托管安装': 'Activate the managed installation after adoption',
  '激活会更新用户 PATH 与环境变量，已打开的终端需要重新启动才能生效。': 'Activation updates the user PATH and environment variables; open terminals must be restarted to take effect.',
  '托管副本校验通过后删除原安装目录': 'Delete the original installation after the managed copy is verified',
  '默认保留原目录；勾选后会在校验成功后永久删除原目录，无法恢复。': 'The original directory is kept by default; when checked, it is permanently deleted after verification and cannot be restored.',
  '生成转入方案': 'Generate adoption plan',
  '生成转入托管方案失败': 'Failed to generate adoption plan',
  '外观': 'Appearance',
  '关于': 'About',
  '数据清空': 'Data cleanup',
  '主题与语言': 'Theme & language',
  '界面与动效': 'Interface & motion',
  '强调色': 'Accent color',
  '强调色预设': 'Accent presets',
  '强调色用于按钮、链接、选中状态与进度指示，自定义颜色会随深浅主题自动调整明暗。': 'Accent color is used for buttons, links, selections and progress indicators; custom colors adjust brightness automatically for light and dark themes.',
  '可选择预设强调色，或输入十六进制颜色（例如 #22c55e）。': 'Choose a preset accent color or enter a hex color (for example #22c55e).',
  '自定义颜色': 'Custom color',
  '选择自定义强调色': 'Pick custom accent color',
  '自定义强调色十六进制值': 'Custom accent hex value',
  '自定义 {color}': 'Custom {color}',
  '应用': 'Apply',
  '请输入有效的十六进制颜色，例如 #5875ff': 'Enter a valid hex color, for example #5875ff',
  '钴蓝': 'Cobalt',
  '紫罗兰': 'Violet',
  '青碧': 'Teal',
  '琥珀': 'Amber',
  '玫瑰': 'Rose',
  '调整界面密度与动画效果，设置会立即生效并保存到本地。': 'Adjust interface density and animations; changes take effect immediately and are saved locally.',
  '界面密度': 'Interface density',
  '舒适': 'Comfortable',
  '紧凑': 'Compact',
  '紧凑模式会缩小间距、控件高度与表格行高，适合小屏幕或高信息密度。': 'Compact mode reduces spacing, control heights and table row heights; useful on small screens or for dense information.',
  '动效': 'Motion',
  '标准': 'Standard',
  '减弱动效': 'Reduced motion',
  '减弱动效会停用页面切换、悬停与进度动画。': 'Reduced motion disables page transitions, hover and progress animations.',
  '版本与构建信息': 'Version & build info',
  '当前应用的版本、运行环境与开源许可信息。': 'Version, runtime environment and open-source license information for this app.',
  '欢迎前往 GitHub 查看源码、反馈问题或参与贡献。': 'Visit GitHub to view the source, report issues or contribute.',
  'Lambda 是一个开源的本地工具链管理器，用于统一检测、安装、升级、切换与清理 Go、Rust、Node.js、Java、Python、.NET、C/C++ 等语言工具链，以及 Maven、Gradle、CMake 等构建工具和 Git 相关工具。内置镜像配置、依赖清理、缓存迁移、健康诊断与配置快照，让开发环境保持清晰可控。': 'Lambda is an open-source local toolchain manager that detects, installs, upgrades, switches and cleans up language toolchains such as Go, Rust, Node.js, Java, Python, .NET and C/C++, build tools such as Maven, Gradle and CMake, and Git-related tools. Built-in mirror configuration, dependency cleanup, cache relocation, health diagnostics and configuration snapshots keep your development environment clean and under control.',
  '不可恢复': 'Irreversible',
  '全选': 'Select all',
  '已选择 {n} 项': '{n} selected',
  '选择要永久清空的本地数据类别，生成方案并预览确认后才会执行。': 'Choose local data categories to permanently clear; nothing runs until you preview and confirm the plan.',
  '清空操作会从磁盘永久删除所选数据且无法恢复；受管工具链、激活环境与配置文件不受影响。': 'Cleanup permanently deletes the selected data from disk and cannot be undone; managed toolchains, activation environment and configuration files are unaffected.',
  '本地设置': 'Local settings',
  '已完成任务的历史记录、日志与历史方案快照': 'History, logs and plan snapshots of finished tasks',
  '修改配置前自动保存的备份，清空后无法恢复历史配置': 'Automatic backups saved before configuration changes; clearing them removes the ability to restore old configs',
  '清理存储时移入隔离区的文件，清空后无法恢复': 'Files moved into quarantine during storage cleanup; clearing them cannot be undone',
  '已下载的安装包缓存，后续安装时会重新下载': 'Downloaded package cache; future installations will download again',
  '工作区根目录与手动检测目录设置，不影响工具链安装和激活环境': 'Workspace roots and manual scan directories; does not affect installed toolchains or activation',
  '生成清空方案': 'Generate cleanup plan',
  '生成清空数据方案失败': 'Failed to generate data cleanup plan',
  '请至少选择一个要清空的数据类别': 'Select at least one data category to clear',
  '工作区、数据目录、检测目录、数据清空、外观与关于': 'Workspace, data directory, scan directories, data cleanup, appearance and about',
  '清空 Lambda 本地数据': 'Clear Lambda local data',
  '清空任务记录': 'Clear task history',
  '清空配置快照': 'Clear config snapshots',
  '清空隔离区': 'Clear quarantine',
  '清空下载缓存': 'Clear download cache',
  '重置本地设置': 'Reset local settings',
  '已完成任务的历史记录、日志与方案快照': 'History, logs and plan snapshots of finished tasks',
  '已完成任务的历史记录、日志与方案快照；正在执行的任务及其记录会保留': 'History, logs and plan snapshots of finished tasks; running tasks and their records are preserved',
  '配置修改前自动保存的快照文件，清空后无法恢复历史配置': 'Snapshot files saved automatically before configuration changes; clearing them removes the ability to restore old configs',
  '清理时移入隔离区的文件与索引，删除后不可恢复': 'Files and index moved into quarantine during cleanup; deletion cannot be undone',
  '已下载的安装包缓存，后续安装会重新下载': 'Downloaded package cache; future installations will download again',
  '工作区根目录与手动检测目录设置': 'Workspace roots and manual scan directory settings',
  '所选数据将从磁盘永久删除，无法通过 Lambda 恢复，请确认后再执行。': 'The selected data will be permanently deleted from disk and cannot be restored by Lambda; please confirm before continuing.',
  '清空任务记录会同时删除历史方案快照，之前的任务详情将无法再查看。': 'Clearing task history also removes historical plan snapshots; previous task details will no longer be viewable.',
  '隔离区中的文件是清理时保留的原始数据，清空后无法恢复。': 'Files in quarantine are original data kept during cleanup; clearing them cannot be undone.',
  '重置设置会清空工作区根目录和手动检测目录，不影响已安装工具链与激活环境。': 'Resetting settings clears workspace roots and manual scan directories without affecting installed toolchains or activation.',
  '已清空所选本地数据': 'Selected local data cleared',
  '搜索全局包…': 'Search global packages…',
  '搜索全局包': 'Search global packages',
  '选择以批量操作': 'Select for batch actions',
  '全选当前筛选结果': 'Select all filtered packages',
  '没有匹配的全局包': 'No matching global packages',
  '尝试其他关键词或清空搜索。': 'Try another keyword or clear the search.',
  '折叠全局包': 'Collapse global packages',
  '展开全局包': 'Expand global packages',
  '折叠分组': 'Collapse group',
  '展开分组': 'Expand group',
  '折叠全部分组': 'Collapse all groups',
  '展开全部分组': 'Expand all groups',
  '已选 {n} 个包': '{n} packages selected',
  '取消选择': 'Clear selection',
  '升级所选（{n}）': 'Upgrade selected ({n})',
  '卸载所选（{n}）': 'Uninstall selected ({n})',
  '请先选择要升级的包': 'Select packages to upgrade first',
  '请先选择要卸载的包': 'Select packages to uninstall first',
  '所选包均为最新版本': 'All selected packages are up to date',
  '批量升级所选全局包': 'Upgrade selected global packages',
  '批量卸载所选全局包': 'Uninstall selected global packages',
};

let mode = 'system';
let locale = 'zh-CN';
const listeners = new Set();

function normalizeMode(value) {
  return value === 'zh-CN' || value === 'en' || value === 'system' ? value : 'system';
}

function detectSystemLocale() {
  if (typeof window === 'undefined' || typeof navigator === 'undefined') return 'zh-CN';
  const candidates = [];
  if (Array.isArray(navigator.languages)) candidates.push(...navigator.languages);
  if (navigator.language) candidates.push(navigator.language);
  for (const value of candidates) {
    const lang = String(value || '').trim().toLowerCase();
    if (lang.startsWith('zh')) return 'zh-CN';
    if (lang.startsWith('en')) return 'en';
  }
  return 'zh-CN';
}

/** Resolve an explicit mode ('system' | 'zh-CN' | 'en') to a concrete locale. */
export function resolveLocale(nextMode = mode) {
  const m = normalizeMode(nextMode);
  if (m === 'zh-CN' || m === 'en') return m;
  return detectSystemLocale();
}

function applyDocumentLocale() {
  if (typeof document !== 'undefined' && document.documentElement) {
    document.documentElement.lang = locale;
  }
}

/** Load the saved language preference and apply it. Call once at startup. */
export function initLocale() {
  mode = 'system';
  if (typeof localStorage !== 'undefined') {
    try {
      mode = normalizeMode(localStorage.getItem(STORAGE_KEY));
    } catch { /* ignore */ }
  }
  locale = resolveLocale(mode);
  dynamicCache = new Map();
  applyDocumentLocale();
  return locale;
}

export function getLocale() {
  return locale;
}

export function getLocaleMode() {
  return mode;
}

export function getSupportedLocales() {
  return SUPPORTED.slice();
}

export function setLocaleMode(next) {
  mode = normalizeMode(next);
  locale = resolveLocale(mode);
  dynamicCache = new Map();
  if (typeof localStorage !== 'undefined') {
    try {
      if (mode === 'system') localStorage.removeItem(STORAGE_KEY);
      else localStorage.setItem(STORAGE_KEY, mode);
    } catch { /* ignore */ }
  }
  applyDocumentLocale();
  for (const fn of listeners) {
    try { fn(locale); } catch (err) { console.warn('locale listener failed', err); }
  }
  return locale;
}

export function onLocaleChange(fn) {
  if (typeof fn !== 'function') return () => {};
  listeners.add(fn);
  return () => listeners.delete(fn);
}

// ---- Backend message templates ------------------------------------------

// Backend DTOs (plans, tasks, diagnostics, provider metadata, errors and
// config results) are produced in Chinese by the Go core. Most of them contain
// runtime placeholders, either Go fmt verbs (%s / %d / %q / %w ...) or named
// `{name}` slots. Compile those keys into anchored patterns so dynamic text
// can be translated without per-call-site dictionaries.

const TEMPLATE_PLACEHOLDER_RE = /\{(\w+)\}|%(?:\[\d+\])?[-+#0 ]*(?:\d+|\*)?(?:\.(?:\d+|\*))?[vTtbcdoOqxXUeEfFgGspw]/g;

function escapeRegExp(value) {
  return String(value).replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function hasTemplatePlaceholder(key) {
  TEMPLATE_PLACEHOLDER_RE.lastIndex = 0;
  return TEMPLATE_PLACEHOLDER_RE.test(key);
}

function compileBackendTemplate(key, value) {
  TEMPLATE_PLACEHOLDER_RE.lastIndex = 0;
  const refs = [];
  let regex = '^';
  let literalLength = 0;
  let goIndex = 0;
  let lastIndex = 0;
  let match;
  while ((match = TEMPLATE_PLACEHOLDER_RE.exec(key))) {
    const literal = key.slice(lastIndex, match.index).replace(/%%/g, '%');
    literalLength += literal.length;
    regex += escapeRegExp(literal);
    const ref = match[1] !== undefined ? match[1] : String(goIndex++);
    refs.push(ref);
    const trailingLiteral = match.index + match[0].length >= key.length;
    regex += trailingLiteral ? '([\\s\\S]*)' : '([\\s\\S]*?)';
    lastIndex = match.index + match[0].length;
  }
  const tail = key.slice(lastIndex).replace(/%%/g, '%');
  literalLength += tail.length;
  regex += escapeRegExp(tail) + '$';
  return {
    key,
    value,
    refs,
    regex: new RegExp(regex),
    literalLength,
    startsWithPlaceholder: /^\{|^%/.test(key),
  };
}

let dynamicCache = new Map();

const BACKEND_EXACT = new Map();
const BACKEND_TEMPLATES = [];
for (const [key, value] of Object.entries(BACKEND_MESSAGES)) {
  if (typeof value !== 'string' || key === '') continue;
  if (hasTemplatePlaceholder(key)) {
    const compiled = compileBackendTemplate(key, value);
    // A template with no literal anchor would match unrelated text; skip it.
    if (compiled.literalLength > 0) BACKEND_TEMPLATES.push(compiled);
  } else {
    BACKEND_EXACT.set(key, value);
  }
}
// Backend code builds some messages by appending an annotation or suffix
// fragment (for example `msg += "（新位置副本已清理）"`). Keys that start with
// Chinese punctuation, plus a few known appended phrases, become suffix
// templates so `prefix + annotation` translates both halves recursively.
const SUFFIX_KEY_RE = /^[；，。、（]/;
const EXTRA_SUFFIX_KEYS = new Set(['并清理新位置副本']);
for (const [key, value] of Object.entries(BACKEND_MESSAGES)) {
  if (typeof value !== 'string' || key === '') continue;
  if (!SUFFIX_KEY_RE.test(key) && !EXTRA_SUFFIX_KEYS.has(key)) continue;
  let join = '';
  if (key.startsWith('（') && !value.startsWith(' ')) join = ' ';
  if (EXTRA_SUFFIX_KEYS.has(key)) join = ' ';
  const compiled = compileBackendTemplate(`{prefix}${key}`, `{prefix}${join}${value}`);
  if (compiled.literalLength > 0) BACKEND_TEMPLATES.push(compiled);
}
// Backend code also builds prefixed titles/messages by concatenating a literal
// ending with ": " with a dynamic value (for example `titlePrefix := "迁移缓存: "`).
// Synthesize `<key>{0}` templates for those literals unless an explicit
// template already exists.
for (const [key, value] of Object.entries(BACKEND_MESSAGES)) {
  if (typeof value !== 'string' || key === '') continue;
  if (!key.endsWith(': ') || !value.endsWith(': ')) continue;
  if (Object.prototype.hasOwnProperty.call(BACKEND_MESSAGES, `${key}{0}`)) continue;
  const compiled = compileBackendTemplate(`${key}{0}`, `${value}{0}`);
  if (compiled.literalLength > 0) BACKEND_TEMPLATES.push(compiled);
}
BACKEND_TEMPLATES.sort((a, b) => b.literalLength - a.literalLength);
const BACKEND_TEMPLATES_BY_FIRST = new Map();
const BACKEND_WILDCARD_TEMPLATES = [];
for (const tpl of BACKEND_TEMPLATES) {
  if (tpl.startsWithPlaceholder) {
    BACKEND_WILDCARD_TEMPLATES.push(tpl);
    continue;
  }
  const first = tpl.key[0];
  const list = BACKEND_TEMPLATES_BY_FIRST.get(first) || [];
  list.push(tpl);
  BACKEND_TEMPLATES_BY_FIRST.set(first, list);
}

const hasOwn = (obj, key) => Object.prototype.hasOwnProperty.call(obj, key);

function findBackendTemplate(source) {
  const bucket = BACKEND_TEMPLATES_BY_FIRST.get(source[0]) || [];
  let i = 0;
  let j = 0;
  while (i < bucket.length || j < BACKEND_WILDCARD_TEMPLATES.length) {
    let tpl;
    if (j >= BACKEND_WILDCARD_TEMPLATES.length
      || (i < bucket.length && bucket[i].literalLength >= BACKEND_WILDCARD_TEMPLATES[j].literalLength)) {
      tpl = bucket[i++];
    } else {
      tpl = BACKEND_WILDCARD_TEMPLATES[j++];
    }
    const match = tpl.regex.exec(source);
    if (match) return { tpl, match };
  }
  return null;
}

function applyBackendTemplate(source, hit, depth, seen) {
  const { tpl, match } = hit;
  seen.add(source);
  const captures = Object.create(null);
  for (let index = 0; index < tpl.refs.length; index += 1) {
    const raw = match[index + 1] ?? '';
    captures[tpl.refs[index]] = translateDynamicValue(raw, depth + 1, seen);
  }
  seen.delete(source);
  return tpl.value.replace(/\{(\w+)\}/g, (token, name) => (
    hasOwn(captures, name) ? captures[name] : token
  ));
}

function translateSegmented(source, depth, seen) {
  const separators = [['；', '; '], ['：', ': '], ['、', ', ']];
  for (const [sep, outSep] of separators) {
    if (!source.includes(sep)) continue;
    const parts = source.split(sep);
    let out = translateDynamicValue(parts[0], depth + 1, seen);
    for (let index = 1; index < parts.length; index += 1) {
      const withSep = sep + parts[index];
      let suffix = null;
      if (hasOwn(EN, withSep)) {
        suffix = EN[withSep];
      } else if (BACKEND_EXACT.has(withSep)) {
        suffix = BACKEND_EXACT.get(withSep);
      } else if (/[　-〿㐀-鿿＀-￯]/.test(withSep)) {
        const hit = findBackendTemplate(withSep);
        if (hit) suffix = applyBackendTemplate(withSep, hit, depth + 1, seen);
      }
      if (suffix !== null && suffix !== withSep) {
        out += suffix;
      } else {
        out += outSep + translateDynamicValue(parts[index], depth + 1, seen);
      }
    }
    if (parts.length > 1) return out;
  }
  return null;
}

function translateDynamicValue(source, depth, seen) {
  if (locale !== 'en' || depth > 8 || source === '') return source;
  if (seen.has(source)) return source;
  const cached = depth === 0 ? dynamicCache.get(source) : undefined;
  if (cached !== undefined) return cached;

  let out = source;
  if (hasOwn(EN, source)) {
    out = EN[source];
  } else if (BACKEND_EXACT.has(source)) {
    out = BACKEND_EXACT.get(source);
  } else if (/[\u3000-\u303f\u3400-\u9fff\uff00-\uffef]/.test(source)) {
    const hit = findBackendTemplate(source);
    if (hit) {
      out = applyBackendTemplate(source, hit, depth, seen);
    } else {
      out = translateSegmented(source, depth, seen) ?? source;
    }
  }
  if (depth === 0) {
    if (dynamicCache.size >= 4000) dynamicCache.clear();
    dynamicCache.set(source, out);
  }
  return out;
}

/** Translate a source string, interpolating {name} placeholders when given. */
export function t(text, vars) {
  const source = String(text ?? '');
  const out = translateDynamicValue(source, 0, new Set());
  if (vars && typeof vars === 'object') {
    return out.replace(/\{(\w+)\}/g, (match, key) => (
      hasOwn(vars, key) ? String(vars[key]) : match
    ));
  }
  return out;
}

export const translations = EN;
export const backendTranslations = BACKEND_MESSAGES;
