# Writing the EchoMuse user guides

How the pages in `docs/` are written and laid out, so they read as one manual.
It applies to user-facing pages: the Quick Start, the how-to pages and the
reference pages. Contributor documents (the wire contract, module maps, UAT)
follow their own conventions.

## Who we write for

Someone who runs Home Assistant and follows a guide step by step, but isn't a
developer. They are busy, and they want each sentence to make sense the first
time. Pages assume the reader is the dashboard's admin.

## Sentences

1. **Lead with the answer.** Each section opens with what the reader needs; the
   detail follows.
2. **Each step starts with its goal in plain words**, then the action:
   "Check whether it heard you", not "Look for a row".
3. **Write complete sentences.** Keep "the", "set to" and the verb's object.
   No telegraphic fragments ("Choose where:").
4. **Frame UI labels with a verb that fits them:** "select **Push config**",
   "set **Wake word detection** to **On this Echo**". Never put a label straight
   after a preposition ("on **On this Echo**"), never two labels side by side,
   and never more than three labels in one sentence (use a list).
5. **No asides in the middle of a sentence.** Anything longer than a few words
   becomes its own sentence after.
6. **"It", "they", "that" and "which" point at the noun just before them.**
   Otherwise repeat the noun.
7. **Define a term where it is first used on each page**, even if another page
   defines it too. Gloss unavoidable jargon (TWRP, dBm, mDNS) in a phrase, or
   leave it out if the task doesn't need it.
8. **A limitation comes with what EchoMuse does about it,** then what remains.
9. **Give units** ("30–39 °C", "about 15 minutes") and say which number is
   which when two appear together.
10. **No brackets inside brackets**, and no UI quotes longer than a few words in
    the middle of a sentence.
11. **Warnings stay complete.** Anything irreversible, or anything done to the
    reader's own hardware, keeps its full caveat however long it gets.

Plain verbs, varied sentence length, contractions are fine. Never contrastive
negation ("not X, it's Y"), no "worth noting", no corporate verbs. Never
promise future features. Examples a reader speaks use "Hey Jarvis". No real
IP addresses, serial numbers, MAC addresses or network names: use 192.0.2.x
and the demo fleet's names.

## Layout on GitHub

The pages are read on github.com, which sizes every table's columns from its
own content. Prose inside table cells therefore wraps differently in every
table and the page looks uneven. Use these patterns:

| Content | Pattern |
|---|---|
| A short lookup: a name and a phrase | A table, at most three columns, every cell a phrase |
| A reading, setting or message that needs explaining | A `####` heading per item, then a paragraph. Each heading becomes a link anchor |
| "When to worry" for a reading | A short block under the item: **Normal:** …, **Worry when:** …, **What to do:** … |
| A warning about something irreversible or risky | `> [!CAUTION]` (can break the Echo or lose data), `> [!WARNING]` (needs care), `> [!IMPORTANT]` (don't skip) |
| A helpful aside | `> [!TIP]` or `> [!NOTE]`, used sparingly: at most a few per page |
| A long reference list that few readers need | `<details><summary>…</summary>` … `</details>`, with a blank line after `<summary>` so the Markdown inside renders |
| A screenshot | `<img src="images/…" width="720" alt="…">` on its own line, with the numbered callouts explained right after it |
| Steps | A numbered list, one action per step, then a **You should see** line |

Keep code spans for things the reader types or sees verbatim (`root@emos:/ #`,
`wdt`), and **bold** for UI labels.

## Checking a page before it merges

1. **Render it the way GitHub will:**
   `python3 docs/screens/gh_preview.py docs/<page>.md` renders the page
   through GitHub's own Markdown API and screenshots it. Look at every slice.
2. **Blind read:** a reader with only the page and the screenshots does real
   tasks, and flags every place they stall.
3. **Fact check:** every claim is checked against the code.
4. **Reread test:** a reader lists every sentence they had to read twice; fix
   them all.

Screenshots come from the generated pipeline in `docs/screens/` and are never
edited by hand.
