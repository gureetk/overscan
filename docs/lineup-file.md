# Lineup files

Overscan writes every lineup to one YAML file, and adds the lineups of such a file as new lineups ([D112](decisions.md)). The file keeps what was changed in each lineup, and its rules: to keep a copy, to keep the setup in git, or to take it to another server. It is not a backup of the server: [backup.md](backup.md) says how to make one.

## Exporting and importing

- *Channels* → a playlist's *Settings* → *Save as a file* saves `overscan-lineups-<date>.yaml`, with every lineup: the admin's pages call a lineup a playlist, and its groups categories.
- *Channels* → a playlist's *Settings* → *Bring in a file* adds each lineup of the file as a new lineup, and shows the first. It changes no lineup that is there. A lineup whose name another has gets a number after it, such as *Kids (2)*. No account sees the new lineups until one is chosen for it on the *Accounts* page.
- The admin API does both: `GET /api/admin/v1/lineups/file` answers with the file, and `POST /api/admin/v1/lineups/file` imports the file that it is sent ([api/admin.yaml](api/admin.yaml)).

An import is all or nothing: a file with a mistake adds nothing, and the page says what is wrong and where. A server has at most 20 lineups, so a file cannot take it past 20.

## What a file holds

```yaml
# Overscan's lineups: the groups made or changed in each, its channels changed by hand, and its rules.
# Exported from Overscan v1.1.0 on 4 December 2026 at 21:40 UTC. Importing the file adds its lineups as new ones.
kind: overscan-lineups
version: 6
lineups:
  - name: Kids
    own_groups: true
    names:
      remove:
        - "UK |"
    groups:
      - name: Cartoons
        locked: true
        numbers_from: 100
        transcode: never
        failover:
          copies: exact
          sources:
            - main
            - one
        categories:
          - source: main
            name: "Kids: Cartoons"
    channels:
      - source: main
        key: id:granite.one
        title: Granite One HD
        number: 101
        name: Granite One
        group: Cartoons
        hidden: false
        logo: https://logos.example/granite-one.png
        backups:
          - source: one
            key: xtream:1001
      - source: main
        key: id:granite.two
        title: Granite Two
        pack_logo:
          pack: Made up
          picture: uk/granite-two-uk.png
    rules:
      - match:
          source: main
          name: "*Backup*"
        action: exclude
```

- **`kind` and `version`** say what the file is. Overscan refuses a file of a later version, which a later Overscan writes, rather than drop what it does not know. Version 2 adds `own_groups`, a group's `numbers_from`, a merge rule's `sources` and its `prefer: best` ([D138](decisions.md)), version 3 a channel's `logo` ([D141](decisions.md)), version 4 a group's `transcode` ([D147](decisions.md)), version 5 a channel's `pack_logo` ([D185](decisions.md)), and version 6 `names` and `failover`, and a merge rule's `copies: exact` ([D186](decisions.md)); Overscan writes the earliest version that holds what the file has, so that an older Overscan that reads only that version imports the file too, and it reads them all.
- **`lineups`**, each with its **`name`**, and **`own_groups: true`** for a lineup that holds only what its groups take ([D136](decisions.md)); without it, a lineup takes every category of every source.
- **`names`** and **`failover`** ([D186](decisions.md)), of a lineup for its groups that have none, or of a group: `names` has the texts to `remove` from the channels' names, and `prefix: true` for the source's short name in front; `failover` has `copies`, which says when channels are the same (`exact`, by their names; `name`, by their names but for HD and such; `guide`, by their guide IDs; or `none`), the `sources` to play first, by name and in order, and `prefer`, the quality to play first among a source's own copies. A group without one does as its lineup says; `names: {}` keeps a group's names as they are whatever the lineup says. A source that the server lacks leaves the order.
- **`groups`**: the groups that were made or changed by hand, by name, with `hidden`, `locked`, `numbers_from` (its first number, [D137](decisions.md)), `transcode` (`never`, or the name of the profile that transcodes its channels always, [D147](decisions.md); left out for as needed), and the `categories` of the sources that they hold; a category's `name: ""` is a source's channels without a category. The groups that Overscan makes by itself, one for each category, it makes again on import; a lineup with `own_groups` has none but the file's.
- **`channels`**: the channels changed by hand. A channel is known by its `source`, by name, and its `key` there, which stays the same across refreshes; `title` is its name at its source, for people who read the file, and an import does not use it. What was changed: a pinned `number`, a `name`, a `group`, `hidden` (`true` or `false` for a channel hidden or shown by hand, left out for one that follows its group), `locked`, its `logo` set by hand (an address, or `none` for no logo at all) or its `pack_logo`, one chosen from a logo pack (the `pack`'s name, and the `picture`, where the pack's file holds it, [D185](decisions.md)), and the `backups` that play when its stream cannot start, in order. Channels not changed by hand are not in the file: an import takes them from the sources, numbered as usual.
- **`rules`**: the lineup's rules, in order, with the fields that [rules.md](rules.md) describes. A rule's `source`, if it has one, is a source's name, and so are those in a merge rule's `sources`; a name that the server lacks leaves the order.

Sources are found by their names. To use a file on a server whose sources have other names, change the names in the file first. What names a source or a channel that the server lacks is left out, and the import says how much. So is a group's `transcode` that names a profile that the server lacks: the group is then transcoded as needed, until its profile is made and chosen again. And so is a `pack_logo` whose pack or picture the server lacks: the channel then finds its logo by itself, so add the pack, by the same name, before the import.

## What it does not hold

No logo pack's file, only its name and its pictures'. No address, login, token or password: not a source's, an account's or the administrator's. Sources, accounts and devices stay out of the file, and so do the lineup each account sees, accounts' and devices' output profiles, the profiles themselves, a channel's own setting of what is transcoded, which belongs to the channel at its source, and live TV's, and so do sources' short names.

## Writing one by hand

A file is YAML, and any text editor can change it. Overscan refuses what an exported file never has: YAML's anchors, aliases and merges (`&`, `*` before a name, `<<`), tags (`!` before a value, such as `!!str`), several documents in one file, and fields that a lineup file does not have, such as a misspelt one. Names follow the admin's limits: a lineup's at most 50 characters, a group's 100 and a channel's 200, with no control characters. A channel has at most 5 backups and a number from 1 to 999,999 that no other channel of its lineup has; a lineup has at most 200 rules; a file has at most 20 lineups and 2 MB, which hold some 14,000 channels changed by hand. Overscan also refuses a file that nests more deeply than a lineup file does, since YAML takes much longer to read one. A larger file splits into files of fewer lineups, each imported on its own.
