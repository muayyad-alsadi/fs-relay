# Goals Status & Pragmatic Execution Roadmap

This index tracks all goal packages under `goals/`, their execution mode (Independent ⚡ vs Dependent 🔗), dependencies, and progress status.

## 🤖 Agent Guide: How to Create, Claim & Execute Goals

1. **Create a Goal**: Scaffold a new goal package conforming to standards:
   ```bash
   sila goals create <slug> --title="..." --files="path/to/file.go" [--depends-on="..."] [--independent]
   ```
2. **Claim a Goal**: Lock the goal so no other agent duplicates work:
   ```bash
   sila goals claim <slug> --agent=<name> [--note="evaluating..."]
   ```
3. **Launch & Implement**: Follow `facts.md` and `plan.md` until all tests pass:
   ```bash
   /goal goals/<slug>/goal.md
   ```
4. **Progress Updates**: Report status updates during execution:
   ```bash
   sila goals report <slug> "Running e2e test suite"
   ```
5. **Commit with Goal Reference**: Include the goal path in your commit message:
   ```bash
   git commit -m "feat(scope): implement description (goals/<slug>/goal.md)"
   ```
6. **Auto-Reconciliation**: Run `sila goals` to scan commits, mark 🟢 **Implemented**, and clear the claim lock.

## Summary
- **Total Goals**: 13
- 🟡 **Ready to Execute (Pending)**: 0 (0 independent ⚡, 0 unblocked 🔗)
- 🔵 **In Progress (Claimed)**: 1
- 🟢 **Implemented**: 11 (0 verified 📜, 7 unbound ○, 4 stale ⚠️, 0 unverified)
- 🎯 **By Tier**: 0 immediate (Tier 1), 13 roadmap (Tier 2), 0 nice-to-have (Tier 3), 0 wont-fix (Tier 4)
- 📋 **Execution Tasks Progress**: 93/94 completed (98%)

---

## 🔵 In Progress (Claimed Goals)

| Goal Package | Tier | Mode | Agent | Status & Note | Started |
| :--- | :---: | :---: | :--- | :--- | :--- |
| [`admin-web-ui`](admin-web-ui/goal.md) | `🗺️ Roadmap` | `🔗 Dep` | `@claude` | in progress | 2026-12-24 23:46Z |

---

## 🟡 Ready to Execute (Pending Goals)

| Goal Package | Tier | Mode & Sequence | Dependencies | Focus & Description | Launch Command |
| :--- | :---: | :---: | :--- | :--- | :--- |
| [`macos-server`](macos-server/goal.md) | `🗺️ Roadmap` | `🚢 SHIP 🔗 Ready (#9)` | Deps met: macos-client | macOS server — Ship the server, `fs-relay`, for macOS. It goes into the same `fs-relay-macos-un... | `/goal goals/macos-server/goal.md` |

---

## 🟢 Implemented

| Goal Package | Mode | Shape | Verification | Task / Ref | Commit |
| :--- | :---: | :--- | :---: | :--- | :--- |
| [`advisory-record-locks`](advisory-record-locks/goal.md) | `⚡ Indep` | 🚢 SHIP | unbound ○ | Evidence (evidence.md) | `567b390` |
| [`cli-review-fixes`](cli-review-fixes/goal.md) | `⚡ Indep` | 🚢 SHIP | unbound ○ | Evidence (evidence.md) | `d6e8efa` |
| [`startup-validation`](startup-validation/goal.md) | `⚡ Indep` | 🚢 SHIP | unbound ○ | Evidence (evidence.md) | `4d54ee3` |
| [`lock-robustness`](lock-robustness/goal.md) | `⚡ Indep` | 🚢 SHIP | stale ⚠️ | Evidence (evidence.md) | `146793f` |
| [`ci-race`](ci-race/goal.md) | `⚡ Indep` | 🚢 SHIP | stale ⚠️ | Evidence (evidence.md) | `2c99c9e` |
| [`macos-client`](macos-client/goal.md) | `⚡ Indep` | 🚢 SHIP | stale ⚠️ | Git Commit | `d49d47b` |
| [`protocol-limits`](protocol-limits/goal.md) | `⚡ Indep` | 🚢 SHIP | unbound ○ | Git Commit | `a9c6226` |
| [`fs-relay-router`](fs-relay-router/goal.md) | `⚡ Indep` | 🚢 SHIP | stale ⚠️ | Git Commit | `dc35a08` |
| [`duckdb-httpfs`](duckdb-httpfs/goal.md) | `⚡ Indep` | 🚢 SHIP | unbound ○ | Git Commit | `1c8b37e` |
| [`sila-onboarding`](sila-onboarding/goal.md) | `⚡ Indep` | 🚢 SHIP | unbound ○ | Evidence (evidence.md) | `e991617` |
| [`sqlite-rollback-journal`](sqlite-rollback-journal/goal.md) | `🔗 Dep` | 🚢 SHIP | unbound ○ | Evidence (evidence.md) | `eb5dd86` |
