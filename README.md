# Print Projects — a Bespoke app

A compact queue and history for personal 3D-print projects.

This is an **unofficial, third-party app** for [Bespoke](https://github.com/bketelsen/bespoke). Nobody vetted it but its
author. Read [What it does with your stuff](#what-it-does-with-your-stuff)
before installing it, the same as any code you run as yourself.

## Install

From your Bespoke instance directory, with the platform at v0.13.0 or newer:

```sh
go tool bespoke add print-projects
```

That pins this module, writes `apps/print-projects/app.toml` with a free port, and
recompiles your instance stylesheet. Pin a version you have actually read with
`bespoke add print-projects@v0.1.0`.

The directory must be named `print-projects`: the slug names this app's database,
process, and subdomain, and the source picks it.

## What it does with your stuff

- **Stores** in its own SQLite database: your projects, their print history,
  and any photos you attach (up to 8 MiB each, stored as blobs).
- **Talks to** only your instance's local platformd, to publish the
  `print_projects.*` events documented in
  [Events and automation](#events-and-automation). No outbound network
  connections at all.
- **Never** leaves your host.

Like every Bespoke app it runs as your user, so nothing above is *enforced* by
the platform — it is a description you can check against the source
([ADR-0031](https://github.com/bketelsen/bespoke/blob/main/docs/adr/0031-third-party-app-packages.md)).

## Spec

The behavior this app is built to, unchanged from its original private build.

### Records

- `projects` — user-scoped name, source URL, freeform notes, and creation time.
- `print_history` — user-scoped project, print date, notes, and optional image.
  A project with no history means “want to print.” Images are stored in this
  app's SQLite database, limited to 8 MiB and JPEG, PNG, WebP, or GIF.

### Views and actions

- `GET /` — create projects and browse project cards, with unprinted projects
  first. Each card shows its source, notes, and newest-first print history.
- `POST /projects` — create a project.
- `POST /projects/{id}/prints` — add history from a dialog; the date defaults
  to today and an image is optional.
- `POST /projects/{id}/edit` — correct a project's name, URL, or notes.
- `GET /prints/{id}/image` — serve a user-scoped history image.
- `POST /projects/{id}/delete` — delete a project and its history.

### Platform surfaces

- Dashboard card: count waiting-to-print projects, total projects, and prints
  in the last 30 days.
- Live region: every form, intent, and tool mutation refreshes open pages.
- Chat and tools: list/create/delete projects and add/list print history.
- `create-project` intent: selected text becomes a project name.

### Non-goals

- No slicer settings, filament inventory, ratings, search, sharing, or file
  hosting in v1. The URL points to STL/STEP pages or files elsewhere.
- Existing apps have no natural event that should automatically propose a
  print-project intent, so no event banners were added.
- Images are app-local because shared blob storage is only a candidate in the
  internal-services catalog; graduate it when a second app needs uploads.

## Events and automation

The reference for writing automation rules against this app without reading
the source. Rules match on an exact **source** and **event type**, and the two
are spelled differently: the source is the app slug, `print-projects`
(hyphen), while the event types use underscores — `print_projects.print_logged`,
never `print-projects.print_logged`.

| Event type | Fires when | Notification |
| --- | --- | --- |
| `print_projects.project_created` | a project insert commits — from the home form, the create-project intent, or the `create_project` chat tool | no (silent) |
| `print_projects.print_logged` | a print-history insert commits — from the print dialog or the `add_print` chat tool | no (silent) |
| `print_projects.print_milestone` | that insert brings a project to **exactly** 1, 5, or 10 prints | yes, deep-linked to the project card |

Data fields:

- `project_created` (subject: the project id) — `id`, `name`, `source_url`
  (may be empty), and `source`: which surface created it — `"ui"` (form),
  `"intent"`, or `"tool"` (`create_project`).
- `print_logged` (subject: the print-history id) — `project_id`, `print_id`,
  `printed_on` (the print date), `has_image` (always `false` from the
  `add_print` tool — images only come through the form), and `print_count`,
  the project's total **after** this insert, so a rule can react to counts
  without a follow-up query.
- `print_milestone` (subject: the project id) — `project_id`, `name`, and
  `print_count` (1, 5, or 10). The notification groups under
  `print-projects:milestones` and links to `/#project-{id}`.

Milestones fire only at exactly 1, 5, and 10 — the 11th print logs a
`print_logged` event and nothing more. Each milestone's event ID is a
deterministic UUIDv5 of (login, project, count), so the platform's
(source, id) dedup guarantees at most one firing per project per milestone,
even across replayed requests. Edits and deletes (`update_project`,
`delete_project`, the edit form) publish no events, and a publish failure is
logged, never surfaced — the mutation has already committed.

### Tools available to automations

- `list_projects` (no arguments) is registered read-only and is the only tool
  automation rules may call.
- The mutating tools — `create_project`, `update_project`, `add_print`,
  `delete_project` — are unavailable to automations and remain chat-only.

## Developing

`views/*_templ.go` is committed on purpose — instances build this module
straight out of the read-only Go module cache and never run `templ generate`
over it. After editing a `.templ`, run `just ui` and commit the output.

## License

MIT — see [LICENSE](LICENSE).
