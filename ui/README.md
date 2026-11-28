# Shielded Vote Generator UI

A browser-based tool for creating, editing, and publishing shielded voting rounds. Build proposals, configure snapshot settings, and broadcast voting sessions on-chain — all from a single interface.

## Features

- **Round builder** — create voting rounds with binary or multi-choice proposals
- **Snapshot settings** — configure snapshot height and voter eligibility
- **On-chain publishing** — sign and broadcast `MsgCreateVotingSession` / `MsgUpdateVoteManagers` transactions via Keplr
- **JSON import and export** — share a round payload, then import it as a new editable draft
- **Local persistence** — rounds auto-save to localStorage as drafts
- **Proxy delegates** — a Delegate page where any Keplr account asks to be registered as a delegate, ballots on proxy rounds and retires, and a Delegate queue where coordinators propose registrations

## Tech Stack

React, TypeScript, Vite, Tailwind CSS, CosmJS

## Getting Started

```bash
npm install
npm run dev
```

## Scripts

| Command           | Description                         |
| ----------------- | ----------------------------------- |
| `npm run dev`     | Start dev server                    |
| `npm run build`   | Type-check and build for production |
| `npm run preview` | Preview production build            |
| `npm run lint`    | Run ESLint                          |
