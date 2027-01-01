---
name: implement-plans
description: Implement the next unfinished numbered plan, then continue in order through the plan the user names as the last one, each plan led by a new agent with a fresh context that follows the implement skill. Stops only when the user must decide or act. Use only when the user explicitly invokes it.
argument-hint: <last plan to implement, e.g. 11.2.1>
disable-model-invocation: true
---

# Implement the plan queue

You are the coordinator. For each plan, start one new agent, the lead, which
runs the whole `implement` skill for that plan. Never lead a plan, edit its
code or review it yourself. Keep your own context small: leave diffs, logs
and full plans to the leads.

Invoking this skill counts as invoking `implement` for each plan in the queue,
with the same authorization and limits. It covers no other plan or action.

## 1. Build the queue

1. The argument is the last plan to implement, written `LAST` below. If it is
   missing or matches no plan, ask. If it is archived and complete, say so and stop. Queue every numbered plan directly
   in `plans/`, in `sort -V` order, from the first through `LAST`. If `LAST`
   is an umbrella plan whose work is done entirely by its members, continue
   through its last member. Otherwise stop after `LAST` itself, even if
   plans numbered beneath it follow. Check the start of each plan for a status such
   as deferred or parked, and leave those plans out until their stated
   condition is met. Tell the user which you left out. If `LAST` is one of
   them, ask.
2. Read the umbrella plans covering the queue for ordering and points where the user must
   review something. Follow a stated order over the filename order, still ending with `LAST`. Leave out
   umbrella plans whose work is done entirely by their members.
3. Skip archived plans, except those with a `testlog/implement-PLAN/notes.md`
   that does not record completion. Resume those first: a
   plan is archived before its CI is green. From the notes of completed plans in
   the same series, collect provisional choices and changes still waiting for host
   review, and pass the relevant ones to each lead.
4. Tell the user the queue and the branch, then start without waiting for
   confirmation. On `master`, `main` or a detached HEAD, ask for the branch first.

To resume after an interruption, the user repeats the command. If `LAST` is
archived but its notes do not record completion, finish it and stop. The archive and
each plan's notes hold the progress, so keep no separate record.

## 2. Run one plan at a time

Start a lead with a fresh context, not a copy of this conversation. If your
tool cannot do that, say so and stop. Use your own model for the lead unless
the user names another. Never have two leads at once: they share one checkout.

Give the lead this message, with `PLAN` and `BRANCH` filled in, plus any user
answers that affect the plan:

> Lead the implementation of plan PLAN on branch BRANCH. The user explicitly
> invoked this through the `implement-plans` skill, which authorizes the
> commits and pushes that the `implement` skill describes, for this plan only.
> Read `AGENTS.md` and `.agents/skills/implement/SKILL.md` in full and follow
> the skill to its end, resuming if the plan already has a run directory.
>
> Do the lead's work yourself; do not delegate it to another agent. The
> implementer and reviewer still run through the skill's helper.
>
> You cannot talk to the user. Record progress in the run's `notes.md`
> instead of posting updates. Do not end your turn while an agent or CI
> is running: wait with repeated, bounded commands.
>
> Apply the `implement` decision rules. Log provisional choices and deferrals
> in `notes.md` and keep going. Include them in your summary separately from
> user answers. When you need a user decision, permission or required review,
> first finish the work that stays valid under any answer. Then end your turn
> with the questions. Never answer them on the user's behalf.
>
> Start your last message with one of these lines:
> - `RESULT: DONE`, only when the skill's "Finish" conditions are met. Follow
>   with the final commit, the CI run link and the summary the skill requires,
>   in at most 30 lines.
> - `RESULT: NEEDS USER`, followed by each question with what happened,
>   numbered options and your recommendation, understandable without other
>   context. Say what is already committed or pushed.

Then act on the reply:

- **`DONE`**: verify it as described below.
- **`NEEDS USER`**: go to section 3.
- **Anything else**: continue the same lead and tell it to finish. If it is
  gone, or stopped at its own usage limit, confirm it has stopped, wait for
  any limit to renew, then start a new lead with the same message;
  the skill resumes from the run's notes. If two leads in a row stop without
  new progress in the notes, commits or agent turns, ask the user.

### Verify before moving on

Check these yourself instead of relying on the lead's report:

- the plan is in `plans/archive/`, and `notes.md` records completion;
- the current branch is still `BRANCH`, nothing is staged, and the only
  uncommitted files are those `notes.md` lists as the user's;
- after `git fetch origin`, `HEAD` equals `origin/BRANCH`;
- CI is green for that commit:

  ```bash
  python3 .agents/skills/implement/watch_ci.py francoisnt/jailbox \
      BRANCH "$(git rev-parse HEAD)" --once
  ```

  Exit 2 means unknown or still running: run it again without `--once`;
- on `dev`, no macOS test has failed. Add `--workflow macos-checks.yml` to the command
  above, keeping `--once`. Check this commit and every earlier one that any
  `testlog/implement-*/notes.md` still records as open on macOS, however old. Update
  those notes with the result, using the meanings in section 6 of the `implement` skill.
  Exit 1 is a gap to fix, unless a later commit already passed on macOS. Otherwise
  report the result and continue without waiting. Commits with exit 2 stay open for the
  next check.

Send any gap back to the same lead. Once everything holds, tell the user in a few
lines what the plan delivered, its commits and CI link, and which plan is next.
Share provisional choices and deferrals with the user. Pass relevant ones to
the next lead for reassessment before relying on them. Start the next plan
with a new lead without asking unless the user has directed you to pause.

## 3. Stop only for the user

Check each `NEEDS USER` against prior answers and `AGENTS.md`. If already
settled, pass the answer to the lead. If the decision rules in `AGENTS.md`
allow a provisional choice or deferral, have the lead log it and continue.

Stop for decisions that are hard to reverse, including through their effect on
later plans, for required permissions or reviews, and blockers the lead cannot resolve. A change to a file that needs
host review is deferred when the `implement` skill allows it. Relay the question with its
options and recommendation, and wait. Silence is never approval. Do not skip
ahead to a later plan.

Pass the user's answer, in their words, to the same lead, or to a new one if it
is gone. If the answer affects later plans, include it in their messages too.

## Finish

After `LAST`, recheck the commits still open on macOS once and list any that remain
open or untested. Then stop even if more plans remain, and name the next one. List each plan with its result, final commit and CI
link. Point to each plan's provisional decision log in `notes.md`. Check every plan in the queue for unmet acceptance criteria. If any remain, say the queue is finished except for them, not complete. List together every change waiting for host review, with its patch, and every published change to `.github/workflows`, the installer and the build scripts with their inputs. Add the
limitations and follow-ups the leads reported, any plans not
completed and why, and any umbrella plan whose members are now all archived so
the user can decide whether to archive it.
