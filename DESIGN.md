---
name: Refity
description: A container yard for Docker images. Neutral surfaces, one petrol accent, container colours for images.
colors:
  bg: "#f3f6f6"
  surface: "#ffffff"
  sunken: "#e9eeee"
  ink: "#13211f"
  ink-2: "#4e5f5d"
  line: "#dbe2e1"
  line-strong: "#a9b6b4"
  accent: "#0b5766"
  accent-hover: "#084552"
  on-accent: "#ffffff"
  accent-soft: "#dcecef"
  danger: "#ab2a1f"
  danger-solid: "#b83227"
  danger-solid-hover: "#982319"
  danger-soft: "#fae7e4"
  warning: "#7a4f00"
  warning-soft: "#fdf0d2"
  success: "#1d6a3c"
  success-soft: "#dff1e5"
  box-rust: "#b4472f"
  box-ochre: "#d79a2e"
  box-petrol: "#12707f"
  box-navy: "#27456f"
  box-moss: "#6b8a4b"
  box-bone: "#c9bfa8"
  box-slate: "#7b8b95"
  box-plum: "#7c4058"
  scene: "#0c2f38"
  on-scene: "#eef6f6"
  on-scene-2: "#b4cfd2"
  dark-bg: "#0e1617"
  dark-surface: "#152021"
  dark-sunken: "#1d2a2b"
  dark-ink: "#e7efee"
  dark-ink-2: "#a0b2b0"
  dark-line: "#263536"
  dark-line-strong: "#526566"
  dark-accent: "#66c5d4"
  dark-accent-hover: "#8ad5e1"
  dark-on-accent: "#06262c"
  dark-accent-soft: "#17363c"
  dark-danger: "#ff9488"
  dark-danger-solid: "#c23a2e"
  dark-danger-solid-hover: "#d64a3d"
  dark-danger-soft: "#3a1d1a"
  dark-warning: "#f0c26a"
  dark-warning-soft: "#33290f"
  dark-success: "#7fd09b"
  dark-success-soft: "#16301f"
  dark-box-rust: "#c4563d"
  dark-box-petrol: "#1d8797"
  dark-box-navy: "#3f659b"
  dark-box-plum: "#96526c"
typography:
  display:
    fontFamily: "Archivo Variable, system-ui, sans-serif"
    fontSize: "clamp(2.375rem, 6vw, 4.5rem)"
    fontWeight: 680
    lineHeight: 1.04
    letterSpacing: "-0.025em"
    fontVariation: "'wdth' 116"
  headline:
    fontFamily: "Archivo Variable, system-ui, sans-serif"
    fontSize: "1.75rem"
    fontWeight: 650
    lineHeight: 1.2
    letterSpacing: "-0.015em"
    fontVariation: "'wdth' 112"
  title:
    fontFamily: "Archivo Variable, system-ui, sans-serif"
    fontSize: "1.125rem"
    fontWeight: 650
    lineHeight: 1.2
    fontVariation: "'wdth' 112"
  body:
    fontFamily: "Archivo Variable, system-ui, sans-serif"
    fontSize: "0.9375rem"
    fontWeight: 400
    lineHeight: 1.5
  label:
    fontFamily: "Archivo Variable, system-ui, sans-serif"
    fontSize: "0.875rem"
    fontWeight: 580
  code:
    fontFamily: "JetBrains Mono Variable, ui-monospace, monospace"
    fontSize: "0.8125rem"
rounded:
  sm: "4px"
  md: "6px"
  lg: "8px"
spacing:
  xs: "4px"
  sm: "8px"
  md: "16px"
  lg: "20px"
  xl: "48px"
components:
  button-primary:
    backgroundColor: "{colors.accent}"
    textColor: "{colors.on-accent}"
    rounded: "{rounded.md}"
    padding: "0 14px"
    height: "38px"
  button-primary-hover:
    backgroundColor: "{colors.accent-hover}"
  button-quiet:
    backgroundColor: "{colors.surface}"
    textColor: "{colors.ink}"
    rounded: "{rounded.md}"
  button-danger:
    backgroundColor: "{colors.danger-solid}"
    textColor: "#ffffff"
    rounded: "{rounded.md}"
  input:
    backgroundColor: "{colors.surface}"
    textColor: "{colors.ink}"
    rounded: "{rounded.md}"
    height: "40px"
---

# Design System: Refity

One system for two places: the web UI (`frontend/`, branch `master`) and the website with the documentation (branch `gh-pages`).

| What | Where |
|---|---|
| Tokens (source of truth) | `frontend/src/tokens.css` |
| Tokens of the website | `tokens.css` on `gh-pages`, an exact copy |
| Web UI styles | `frontend/src/index.css` |
| Website styles | `styles.css` on `gh-pages` |

**To change the design:** change `tokens.css`, run `npm run check:design` in `frontend/`, and bring this file and the website in line with what it reports. The check runs in CI: it fails when this file and the tokens differ, and warns when the website is behind. New colours become tokens first; neither stylesheet introduces a brand colour of its own.

## Overview

**Creative North Star: "The Container Yard"**

A registry is a yard: images are stacks of containers, and the stacks are the only thing that is painted. Everything around them is quiet ground, white paper and one petrol accent, so an administrator finds a tag, a size or a problem without searching.

The web UI is a tool: dense tables, plain words, no decoration. The website uses the same parts at a larger size, and opens with the yard itself.

**Key Characteristics:**
- Neutral surfaces with a slight green cast, separated by lines and not by shadows
- One accent for what can be clicked, is selected, or is in progress
- Wide, heavy Archivo for headings; the same family at normal width for the rest
- Container colours only on images and on the brand
- A light and a dark theme with equal rank

## Colors

Cool neutrals, one petrol accent, and eight container paints that carry identity instead of meaning.

### Primary
- **Petrol** (`accent`): primary buttons, links, the active navigation item, focus rings, progress. `accent-soft` is the fill of a selected row or item.

### Neutral
- `bg` is the page, `surface` holds tables, panels and the bars at the top, `sunken` holds code, chips and logs.
- `ink` is text, `ink-2` is secondary text. Both reach 4.5:1 on all three surfaces.
- `line` divides, `line-strong` outlines what can be used: inputs and quiet buttons.

### Status
- `danger`, `warning` and `success` with their `-soft` fills. `danger-solid` is only for the button that deletes.

### Container paints
- `box-rust`, `box-ochre`, `box-petrol`, `box-navy`, `box-moss`, `box-bone`, `box-slate`, `box-plum`.

### Scene
- `scene`, `on-scene`, `on-scene-2`: the dark backdrop of the sign-in page, and of the opening, the closing section and the code blocks of the website. Controls on it use the dark theme's accent.

### Named Rules
**The Painted Container Rule.** Container paints belong to image digests, the logo and the yard. They never colour buttons, categories or status. The one exception is rust for the part of a bar that a cleanup removes.

**The One Accent Rule.** If something is petrol, it can be clicked, is selected or is in progress.

## Typography

**Display and Body Font:** Archivo Variable, with width axis
**Mono Font:** JetBrains Mono Variable

Both are self-hosted. Nothing loads from a CDN; the content security policy forbids it.

### Hierarchy
- **Display** (680, up to 4.5rem, width 116%): the opening line on the website. The sign-in page uses it at 2.25rem.
- **Headline** (650, 1.75rem, width 112%): one per page. Sections of the website go up to 2.75rem.
- **Title** (650, 1.125rem, width 112%): sections and dialogs.
- **Body** (400, 0.9375rem in the web UI, 1.0625rem on the website): at most 65 to 72 characters per line.
- **Label** (560 to 580, 0.8125 to 0.875rem): buttons, fields, table heads, navigation.
- **Code** (JetBrains Mono): digests, commands and values to copy. Not for headings or as decoration.

**The Sentence Case Rule.** No all-caps, no letter-spaced labels, no small line above a heading.

Numbers that are compared (sizes, dates, counts) use tabular figures and are aligned right.

## Layout

- Content is at most 1200px wide, with 28px at the sides (16px on phones). The documentation goes to 1440px for its two side columns.
- The top bar is 60px high and stays in place, in the web UI and on the website.
- Pages with settings have a wide main column and a side column of about 20rem.
- Below 960px side columns move under the main column. Below 680px the web UI hides the table columns marked `wide` and shows their content under the name.
- On touch screens every control is at least 44px high.
- Related things are 8 to 20px apart, sections of the web UI 32 to 48px, sections of the website 4 to 7rem.

## Elevation & Depth

Flat. Depth comes from `bg`, `surface` and `sunken`, and from 1px lines.

- **Overlay** (`--shadow`): menus, dialogs, messages, the selection bar, and the screenshot on the website. Nothing else has a shadow.

## Shapes

- 4px for chips and rows in menus, 6px for controls and notices, 8px for panels and tables, 10px for dialogs.
- Bars, meters and containers are nearly square (1 to 2px). They are boxes.

## Components

### Buttons
- **Primary:** petrol, at most one per view.
- **Quiet:** `surface` with a `line-strong` outline. The default.
- **Delete:** quiet with red text, opens a dialog. **Danger:** solid red, only as the confirmation.
- Labels name the action: "Delete 1.1 MB", "Remove tag", never "OK".
- 38px high in the web UI, 32px in tight places, 44px on the website.

### Inputs
- `surface`, `line-strong` outline, 6px corners. Focus is a 2px petrol ring. The label is above the field, a hint below it.

### Navigation
- Sections in the top bar, their pages as tabs. The active item has a 3px petrol line at the bottom edge of the bar.

### Tables
- One frame with lines between rows. The whole row can be clicked. Rows can be sorted and searched; lists that can grow have pages.

### Notices and messages
- Screenshots in the README and on the website show both themes in one picture: light on the left, dark on the right, with a slanted edge.
- Severities are chips: critical in the soft danger fill, high in the soft warning fill, medium and low neutral. The word or the column says which one it is, never the colour alone.
- A notice stays in the page, with a soft fill, an icon and what to do next. A short message at the bottom right confirms something that is done.

### Log
- A `sunken` box with time, repository, what happened and size. It follows new lines until the reader scrolls up. Long runs show one, and it can be downloaded.
- A run says "Checking" while it reads and "Deleting from" only while it deletes.

### Digest mark (signature)
- A small stack of three rows drawn from an image digest (`DigestMark.jsx`). The same image always has the same stack, so tags that share an image are seen at a glance.

### The yard (signature)
- Stacks of containers on the sign-in page and at the top of the website. The only larger motion in the system: containers are let down from above, once. With reduced motion they are already in place.

## Do's and Don'ts

### Do:
- **Do** check both themes and a 390px wide screen before a change is done.
- **Do** say what will be deleted, and from where, before and while it happens.
- **Do** update README screenshots and the website when the design changes.
- **Do** use the shared controls in `frontend/src/components/ui.jsx`, and Lucide icons at 1.0625rem.

### Don't:
- **Don't** write colour values in `index.css` or `styles.css` when a token exists.
- **Don't** use gradients, glass, glows or rows of equal cards with an icon.
- **Don't** colour status with container paints, or images with status colours.
- **Don't** put a coloured line on one side of a notice or panel.
