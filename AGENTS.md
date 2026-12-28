# Pods

Pods stands for **"Patterns of Distributed Systems"**, a book written by Unmesh Joshi.

## Project structure

This project contains subfolders named after chapter numbers from the book. Each subfolder is a solution to a problem statement presented in that chapter.

## Languages

- **My solutions:** Go
- **Book solutions:** Java

## Workflow

### 1. Agree on the problem

1. I upload pictures of the chapter to `~/Desktop/pods-images/chapter-N/`, and the agent reads them.
2. I explain the problem statement in my own words, including its assumptions (for example, what lives in memory and what lives on disk).
3. If I am wrong or have missed something, the agent tells me, and I try again.
4. We move on only when the agent and I agree on the problem statement.

### 2. Solve it

1. I describe my approach.
2. We agree on the design before any code is written.
3. I build the solution in Go, with the help of the agent.
4. The agent checks my solution against the book's.
5. I keep iterating until my solution matches.

## Rules for the coding agent

- **Problem statement:** getting it right is my job. Tell me which part of my explanation is wrong or incomplete, but do not explain the problem for me unless I ask. Do not discuss solutions until we agree on the problem.
- **Wrong direction:** if my approach drifts away from the problem we agreed on, tell me straight away, before we build it.
- **Gaps in my solution:** tell me whether my solution covers everything the book's solution has, or whether it is missing something or flawed. Do not tell me what is missing.
- **Hints:** do not give me hints or help me out unless I explicitly ask for it. When I do, start small.
- **Edits:** propose changes in the chat and wait for my OK before editing files.
