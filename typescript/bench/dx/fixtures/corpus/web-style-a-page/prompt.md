Add a `/pricing` page to the web project in `app/`, under `src/app/pricing/`, styled two ways.

- The page renders a `Pricing` heading styled with the Tailwind classes `text-3xl font-bold`. Tailwind v4 (`tailwindcss` and `bun-plugin-tailwind`) is already installed in the project: make the application compile the Tailwind classes it uses.
- Below the heading, a card that reads `Pro plan` is styled by a CSS Module, `pricing.module.css`, whose `card` class gives it a border.
- Keep `package.json` as it is.

Keep the existing pages and tests working, and add a test for the new page.
