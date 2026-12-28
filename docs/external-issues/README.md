# Issue drafts for other projects

Problems found in other projects while building wsitools, written up as
issues for those projects but not yet filed. wsitools works around each one,
so none blocks it, and the maintainer files them when there's time. The
WSILabs repos keep these drafts in the same place, `docs/external-issues/`,
in the same form.

One file per draft, named `<project>-<slug>.md`. Each starts with this
header, then the issue text as it would be filed:

```markdown
- **Project:** <name>, <repo URL>
- **Status:** draft | filed <issue URL> | dropped (why)
- **Priority:** low
- **Found:** <date>, <how: the work, test or sample that showed it>
- **Owner:** <the repo or session that wrote it>
```

Write the issue for that project's maintainers: what happens, how to
reproduce it with their tool alone, what was expected and why (a spec
section, or their own docs). Keep wsitools' workaround out of the issue
text; note it under the header if it helps.

Update the status when a draft is filed or dropped; don't delete the file.
