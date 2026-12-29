---
title: "A session that ends asks over the page, and gives it back only to the same person"
date: 2026-12-28
status: Accepted
summary: "When a session ends under somebody at work, a sign-in box opens over the page and holds it still. The page goes on only for the same person, by user id. For anyone else, or anyone it cannot be sure of, it loads fresh. A stopped save is never sent by itself."
refs: [4194]
---

- **Date:** 2026-12-28 | **Status:** Accepted | **Pages:** [sign-in](/user-guide/basics/sign-in/), [UI](/developer/architecture/ui/)
- **Decision:** a refused session shuts one gate that every request goes through. A sign-in box opens
  over the page, and the page behind it is inert, sends nothing and shows nothing new. It opens again only
  for the same person: the same user id, and an id that names one human both before and after. A guest, a
  machine user, an agent, an impersonated user, and a token missing from the person's own list are not enough. Then the page
  loads fresh. A read is sent again. A write is not: the person presses Save again. The browser's other
  tabs stop as soon as someone signs out, and stay stopped until they hear that the same person is back.
- **Context:** the console went to the sign-in page as soon as a request was refused, and whatever was
  typed went with it. Three other ways were turned down. **Saving drafts in the browser** leaves one
  person's typing on a shared computer. **Sending a stopped save again by itself** can change something
  after the person has walked away and come back, when they may no longer want it. **Asking each page to
  handle it** means each new page can forget. The cost is that someone we cannot be sure of, such as a
  guest, loses what they typed, and so does anyone who leaves for single sign-on.
