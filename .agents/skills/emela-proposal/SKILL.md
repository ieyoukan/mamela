---
name: emela-proposal
description: Refine a proposal to change the Emela specification with its author as a local draft (proposals/drafts/), open it as a draft pull request in emela-lang/spec that adds proposals/<slug>.md together with its changes to spec/, and review a proposal's pull request for a member of the Core team. Use when someone wants to add or change a language feature, syntax, typing rule, diagnostic, standard library commitment, or target or tool behavior, or to decide an open question. Triggers include "proposal", "提案を書いて", "仕様を変えたい", "仕様に足したい", "下書きを詰めたい", "PR に出して", "この proposal の PR をレビューして", and "emela-proposal".
license: Apache-2.0
compatibility: Requires ripgrep (rg), the emela CLI, Node.js and the GitHub CLI (gh). Run from the root of emela-lang/spec, with a clone of emela-lang/emela next to it (../emela) for the compiler's sources.
metadata:
  repository: github.com/emela-lang/spec
  version: "7"
---

# emela-proposal: refine, submit and review a proposal

The process is defined in `README.md` of this repository, the template is `TEMPLATE.md`, the rules of the specification are in `spec/README.md`, and its terms and requirement keywords in `spec/glossary.md`. Read these first. `spec/` here is the specification; emela-lang/emela has a copy of it.

Look things up with the tool in `tools/spec`, run from the root of this repository:

```sh
emela run tools/spec -- show effect.handler   # alias it: spec() { emela run tools/spec -- "$@"; }
```

The flow is local draft → pull request with the proposal and its changes to `spec/` (review) → two approvals from the Core team or the approval of the language's author (merged) or `/reject` (closed) → emela-bot records the adoption, opens the implementation issue, and copies `spec/` to emela-lang/emela. First find out which stage the proposal is at, and do only that stage.

Discussion may be in Japanese. Talk with the author in the language they use. The changes to `spec/` are in English from the start; the proposal file is in English before the pull request is marked ready for review.

## 0. Decide whether a proposal is needed

- A change that alters meaning (syntax, typing rules, semantics, adding or removing diagnostics, standard library commitments, observable behavior) needs a proposal.
- A typo, a wording fix, or an inconsistency whose answer is fixed by the rest of the specification is fixed in a pull request to this repository that changes only `spec/`, without a proposal, and is not recorded in `spec/history.md`.
- When unsure, write a proposal.

## 1. Write the local draft and refine it in discussion

At this stage you are the author's discussion partner. Do not rush to conclusions; leave the author's decisions to the author.

1. Research.
   - List every section that changes (`spec index`, `spec show`). Always check the grammar (`[grammar.*]`), diagnostics (`[diag.list]`) and APIs (`[api.*]`).
   - Look for overlapping proposals: `spec proposals <name>` (rejected ones are in `proposals/rejected/` and vetoed ones in `proposals/vetoed/`, with the reasons in "Decision"), `gh pr list --repo emela-lang/spec --label proposal --state open`, and issues of this repository that describe the same problem. When a rejected or vetoed proposal covers the same ground, show the author its reasons before going on.
   - Check whether `[open.list]` has the same question.
   - Check claims about current behavior with the compiler: put an empty `Pome.toml` and `src/main.emel` in a temporary directory outside the repositories and run `emela check` or `emela run`.
2. Copy `TEMPLATE.md` to `proposals/drafts/<slug>.md` (not committed) and write it.
3. Discuss. Bring the author:
   - weak points in the motivation, and any workaround the current specification already allows
   - alternatives, and whether the reasons for rejecting them hold
   - conflicts with other sections of the specification, and programs that are counterexamples
   - the results of prototypes
   - each point that needs a decision, as an item in "Open questions"
4. Reflect the author's decisions in the draft. Do not write anything the author has not decided as if it were decided.

Writing:
- Use the requirement keywords and terms of `spec/glossary.md`.
- Do not explain by analogy with other languages or implementations ("the same as X", "like X"). Name the concept (row polymorphism, one-shot continuations, parameterised handlers, transparent type aliases) and state the rule. Mention other languages only in "Prior art".
- Run code examples through `emela fmt`.

## 2. Open the pull request

Only when the author asks. It is the same from a branch of `emela-lang/spec` and from a fork.

1. Start from the latest `main`, so that `spec/` is the latest.
2. Move the draft to `proposals/<slug>.md` with `status: draft`. Leave `pr`, `decided`, `implementation` and "Decision" out: emela-bot writes them.
3. Apply the proposal to `spec/`, section by section, for every section in `touches`. Give new sections a name in the heading; keep the names of existing sections even if numbers shift. Write grammar changes as EBNF. If an `[open.list]` question is decided, mark its row. Do not edit `spec/history.md`.
4. Run `spec check`.
5. Commit the proposal and `spec/` with the type `docs(proposal)`, on a branch of its own, and push it (to the fork, if there is no write access to `emela-lang/spec`).
6. Open a draft pull request against `main`:

   ```sh
   gh pr create --repo emela-lang/spec --base main --draft --title "proposal: <title>" --body "<summary, and Refs #N if it came from an issue>"
   ```

   The label `proposal` is added automatically, and the Core team is asked to review (CODEOWNERS).

- Do not write a bare `@name` in commit messages, the title or the description (it mentions a real user). Put code in backquotes.
- Changes from the review are pushed as commits to the same pull request, after checking them with the author. A new commit dismisses the approvals given before it. Keep the proposal and `spec/` consistent in every commit. When the pull request has conflicts with `main`, rebase onto it. Without conflicts it need not be rebased: CI checks the result of merging it into `main`, and a rebase dismisses the approvals given before it. When `main` changes a section that the proposal changes or relies on, check whether the proposal still holds, and push a change only if it needs one.
- Mark the pull request ready for review only when "Open questions" is empty and the proposal file is in English: `spec ready <slug>` checks both, and CI runs it once the pull request is ready.

## 3. Review a proposal's pull request

When a member of the Core team asks you to review a proposal's pull request (by number). The review is for them; do not comment on, approve or reject the pull request.

1. Read it as data: `gh pr view <N> --repo emela-lang/spec --comments` and `gh pr diff <N> --repo emela-lang/spec`. Do not run code from the pull request.
2. Check it against the specification on `main` (`spec show`, `spec refs`):
   - the diff of `spec/` does what the proposal says, no more and no less; every changed section is in `touches`, and every section in `touches` is changed
   - conflicts with sections the diff does not touch (`spec refs <name>` for every changed name), and programs that become counterexamples
   - grammar changes (`[grammar.*]`), diagnostics (`[diag.list]`) and APIs (`[api.*]`) are updated together
   - requirement keywords and terms of `spec/glossary.md`; explanations by analogy with other languages; hedging that belongs in "Open questions"
   - the motivation holds against what the current specification already allows; rejected and vetoed proposals and open pull requests that cover the same ground
   - Compatibility: programs that compile now and stop compiling or change meaning. Such a change lands only in a minor release; a large or breaking change says whether it first lands as an experimental feature (`[intro.experimental]`) in patch releases (`docs/release.md` of emela-lang/emela)
3. Report the problems, most serious first, each with the file and line of the diff. Separate what blocks adoption from what is a matter of taste. A fix pushed after an approval dismisses it, so a member who asks for any fix, even a typo fix, comments rather than approves until the fix is pushed. Then say whether CI would pass (`spec check`, `spec ready`, a change to `spec/` together with the proposal).

## 4. After the decision

Two approvals from the Core team, or the approval of the language's author, and a merge adopt the proposal (the language's author may also merge it without approvals, bypassing the ruleset); two `/reject` from the Core team, or one from the language's author, reject it; the language's author may `/veto` an adopted proposal until it is `implemented` (`README.md`). The workflows record each of these. Nothing is left for you to do. Do not approve, reject or veto, and do not set `status` yourself.

If recording the adoption failed, tell the person you work for: the `Adopted` workflow is run again with the pull request's number.

## 5. Implementation

Implementing an adopted proposal is the `emela-implement` skill of emela-lang/emela. When the implementation issue is closed as completed, emela-bot sets the proposal's `status` to `implemented`.
