// ripwire-first for OpenCode: pass each bash call to the shared hook in
// .agents/hooks/ripwire-first.py. Exit 2 blocks, with its message.
import { spawnSync } from "node:child_process"

export const RipwireFirst = async ({ worktree }) => ({
  "tool.execute.before": async (input, output) => {
    if (input.tool !== "bash") return
    const r = spawnSync("python3", [`${worktree}/.agents/hooks/ripwire-first.py`], {
      input: JSON.stringify({
        session_id: input.sessionID,
        cwd: worktree,
        tool_name: "bash",
        tool_input: { command: output.args.command },
      }),
      encoding: "utf8",
    })
    if (r.status === 2) throw new Error(r.stderr.trim())
  },
})
