# 给 tct 安装 Skill

适用读者：使用 Codex、Claude Code 或其他支持 Skill 的 Agent 工具，希望 Agent 自动掌握 `tct` 用法的用户。

完成目标：用一条命令把 `tct` 的 Skill 安装到 Agent 的 skills 目录，确认安装位置，学会更新和卸载。

## 1. Skill 是什么

Skill 是一份写给 Agent 的操作说明，文件名固定为 `SKILL.md`。文件开头有一段 YAML 元数据，记录名称和适用场景。正文写清楚什么时候使用这个工具、按什么顺序执行命令、遇到错误怎么处理。

Agent 启动时读取 skills 目录里的文件。装了 `tct` Skill 之后，Agent 知道 `tct` 能创建腾讯云抢占式实例，知道标准流程是 `plan`、`up`、`check`、`exec`、`down`，也知道调用时要加 `--json`。

## 2. 安装 Skill 的理由

Agent 直接运行 `tct` 时有三处信息缺口：

1. `tct` 的能力范围和适用场景。
2. 创建实例要带的 `--ttl` 和成本规则。
3. JSON 结构、错误码和恢复动作。

Skill 把这三件事写进 Agent 的上下文。Agent 读完就知道完整流程、成本规则和恢复方法。

## 3. 一条命令安装

先确认 `tct` 已安装：

```bash
tct --version
```

按使用的 Agent 选择客户端：

```bash
tct skill install --client codex
```

这条命令写入 `~/.codex/skills/tct/SKILL.md`，Codex 的所有会话都能读取。

```bash
tct skill install --client claude
```

这条命令写入 `~/.claude/skills/tct/SKILL.md`，Claude Code 的所有会话都能读取。

```bash
tct skill install --client agents
```

这条命令写入当前项目的 `.agents/skills/tct/SKILL.md`，读取项目级 `.agents/skills` 目录的 Agent 都能使用。

命令会创建目录 `tct`，写入 `SKILL.md`，目录权限为 `0755`，文件权限为 `0644`。

## 4. 安装到当前项目

把 Skill 放进项目目录，跟随仓库分发：

```bash
tct skill install --client codex --project
```

这条命令写入 `./.agents/skills/tct/SKILL.md`。路径相对当前工作目录，在哪个目录执行就写到哪个项目。

项目级安装适合团队共享。把 `.agents/skills/tct/SKILL.md` 提交到仓库，其他成员拉取后 Agent 就能读到。

## 5. 写到指定位置

自定义 Agent 使用其他目录时，用 `--dest` 指定完整文件路径：

```bash
tct skill install --dest /path/to/skills/tct/SKILL.md
```

`--dest` 指向文件，文件名必须是 `SKILL.md`。指向已有目录或没带扩展名的路径时，命令自动写入该目录下的 `SKILL.md`。父目录由命令创建。

## 6. 验证安装

查看 Skill 内容：

```bash
tct skill show
```

这条命令把 `SKILL.md` 的完整内容打印到终端。内容以 `---` 开头，包含 `name: tct` 和 `description` 两行。

查看 Codex 的安装路径：

```bash
tct skill path --client codex
```

输出目标文件的完整路径。确认文件存在：

```bash
ls -l ~/.codex/skills/tct/SKILL.md
```

在 Codex 里新建会话，输入「用 tct 开一个两小时的代理」，Agent 能读出 Skill 并给出 `tct plan`、`tct up --ttl 2h` 这类命令，说明安装生效。

## 7. 更新 Skill

升级 `tct` 之后，Skill 内容可能随版本更新。重新执行安装命令即可：

```bash
tct skill install --client codex --force
```

`--force` 覆盖已有文件。命令保留原来的目录结构，只替换 `SKILL.md`。

覆盖前可以对比版本：

```bash
tct skill show > /tmp/tct-skill-new.md
diff /tmp/tct-skill-new.md ~/.codex/skills/tct/SKILL.md
```

## 8. 卸载 Skill

删除对应文件：

```bash
rm ~/.codex/skills/tct/SKILL.md
rmdir ~/.codex/skills/tct
```

Claude Code 的路径换成 `~/.claude/skills/tct`。项目级安装删除 `./.agents/skills/tct`。

删除后新开的 Agent 会话按目录现状加载 Skill。

## 9. Skill 和 MCP 的分工

Skill 是说明书。它告诉 Agent 命令怎么用、流程怎么排、成本怎么控。连接和操作由 MCP 服务或 shell 完成。

MCP 是连接通道。`tct mcp` 启动 stdio 服务，把 `plan`、`up`、`status`、`exec`、`check`、`down` 等能力暴露成结构化工具。Agent 通过 MCP 调用工具，参数和返回值都是 JSON。

两种接入方式可以同时使用：

- 只装 Skill：Agent 通过 shell 运行 `tct` 命令，适合本地开发和手动排障。
- 只配 MCP：Agent 直接调用工具，参数有 schema，适合固定流程。
- 同时安装：Skill 提供流程和规则，MCP 提供带 schema 的调用入口，适合长时间运行的自动化。

同时使用时，Skill 里的成本规则仍然有效。MCP 的 `up` 工具也要传 `ttl`，结束时调用 `down` 工具并传 `confirmed: true`。

## 10. 常见问题

安装时提示目标文件已存在，说明之前装过。命令默认拒绝覆盖，加 `--force` 覆盖：

```bash
tct skill install --client codex --force
```

安装到了错误目录：

```bash
tct skill path --client codex
```

先确认路径，再删除旧文件，重新安装。

需要确认 Agent 是否加载 Skill 时，检查客户端使用的 skills 目录。Codex 读取 `~/.codex/skills`，Claude Code 读取 `~/.claude/skills`。目录名和文件名都要完全匹配，路径是 `skills/tct/SKILL.md`。

MCP 和 Skill 同时安装后 Agent 出现重复操作时，在 Agent 指令里写明优先使用 MCP 工具，shell 命令用于本地调试。Skill 正文的标准流程和 MCP 工具名一一对应，Agent 按同一顺序执行即可。
