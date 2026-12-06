# Triage labels

The skills speak in terms of five canonical triage roles. This file maps those roles to the label strings used in
this repository's issue tracker.

| Role              | Label in this tracker | Meaning here                                                 |
| ----------------- | --------------------- | ------------------------------------------------------------ |
| `needs-triage`    | `needs-triage`        | Not yet evaluated                                            |
| `needs-info`      | `needs-info`          | Waiting on the reporter for more information                 |
| `ready-for-agent` | `ready-for-agent`     | Fully specified; an agent can do it without the owner        |
| `ready-for-human` | `ready-for-human`     | Waiting on the owner: a decision, or a step only they can do |
| `wontfix`         | `wontfix`             | Will not be actioned                                         |

Agents implement in this repository, so `ready-for-human` never means "a person writes the code".

Only `wontfix` exists on GitHub today. Create a missing label with `gh label create` the first time it is
needed, not before.
