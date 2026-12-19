---
name: seo-metadata
description: >-
  Use when writing or fixing a public page's SEO metadata, crawlability or page-speed signals: title and meta
  description, headings, image alt text, word count, Open Graph / JSON-LD, robots.txt, sitemap.xml, llms.txt,
  favicon and manifest, soft 404s, security headers, render-blocking CSS, or when someone pastes an SEO audit
  (Lighthouse, PageSpeed, SEO checker) report. Covers single-page apps (Vite/React) and server-rendered apps (Next.js).
---

# SEO metadata and crawlability

Audit tools read the **raw HTML the server sends**, often without running JavaScript. Fix what they see, then
check it the way they check it. Never claim a fix works until you have looked at the built output.

## 1. Find out how the tool sees the page
- Word count, headings and links are measured on the served HTML. A client-rendered app (`<div id="root"></div>`) scores
  ~13 words even if the rendered page has 1,000. Verify with `curl -s <url> | <strip tags> | wc -w`, never in the browser.
- Some tools render JS but do not scroll, so lazy-loaded sections never count either.
- Pasted reports may come from an older deploy. If a fix is already in the code, say so and ask for a redeploy.

## 2. On-page basics (in the served HTML)
- **Title:** unique, about 50–60 characters, brand last or first consistently.
- **Meta description:** 120–155 characters, unique per page. 160 characters was flagged as too long (about 1,040 px
  against a 1,000 px limit). Keep the same promise in `og:description` and `twitter:description`.
- **Headings:** exactly one `<h1>`, then `<h2>` sections and `<h3>` items. Do not skip levels.
- **Words:** aim for 600+ visible words on a landing page. Write real copy about what the product does; only state
  features you have verified in the code (no invented retries, limits or integrations).
- **Images:** every `<img>` has descriptive `alt` text, including the logo (`"<Product> logo"`). Some checkers flag
  `alt=""` as missing, so use text unless the image is truly invisible decoration.
- **Links:** 3+ distinct internal links in the served HTML (docs, API spec, `llms.txt`), plus external links to the
  company site and real social profiles (`rel="me noopener"`). Never invent social URLs; ask for them.
- **Canonical, robots meta, Open Graph, Twitter card** with absolute URLs and an `og:image` (1200x630) with alt text.
- **Structured data (JSON-LD):** `Organization` (with `sameAs`), `WebSite`, `WebPage` with `dateModified`, and
  `SoftwareApplication` / `Product` where it fits. Add `<meta property="article:modified_time">` for freshness.

## 3. Single-page apps: put the copy in the HTML
Do this at build time, not by hand-writing a second copy:
1. Keep the landing copy in one typed data module (headings, paragraphs, use cases).
2. A build plugin renders that data to plain HTML and injects it inside the root element
   (`<div id="root"><!--__PRERENDER__--></div>`). React replaces it on mount.
3. Wrap it in start/end comment markers. The server strips the block from every route except `/`, so login and
   dashboard pages do not flash landing text or get indexed with it.
4. Give the block inline CSS that matches the real page: full width, the page's background (also on `html`, via `html:has(.prerender)`), readable text. A narrow centred column on a white page looks broken while a slow connection loads the app.
5. Render the same data in the React page as a visible section. Do not hide text with CSS to game crawlers.
6. Next.js / server-rendered apps already ship HTML: use the Metadata API (`generateMetadata`) and make sure the
   content is not behind client-only components.

## 4. Files crawlers and AI tools look for
| File | Notes |
| --- | --- |
| `robots.txt` | Allow public pages, disallow login, API, workspace and embed paths, list the sitemap. |
| `sitemap.xml` | Only indexable URLs, each with `<lastmod>` (the build date is fine when pages rebuild on change). |
| `llms.txt` | llmstxt.org format: `# Name`, `> summary`, then sections of `- [link](url): note`. Generate it from the same data as the page. |
| `manifest.webmanifest` + icons | Google does not support SVG favicons: ship `favicon.ico`, 16/32 px PNG, 192/512 PNG, apple-touch-icon. Use the one real logo everywhere. |
| `ads.txt` | Only needed if the site sells ad space. Skip it otherwise and say why. |

Generate `robots.txt`, `sitemap.xml` and `llms.txt` in the build, serve them in the dev server too, and add them to
the server's public-file list so they are reachable without a session.

## 5. Status codes and indexing
- **Soft 404:** an SPA fallback that returns 200 for any address is flagged. Keep a list of the app's route roots on
  the server; known routes get 200, everything else gets the app HTML with a **404** status plus `noindex`.
  Add a test that parses the client router and fails when the server list and the router differ.
- Pages that share the landing HTML (login, dashboard) must not carry the landing canonical: send `noindex, follow`.
- Redirect `http` to `https`, and keep one canonical host.

## 6. Security headers (reported by SEO tools too)
Set once in a middleware, never overriding a header a route already set:
- `X-Content-Type-Options: nosniff`
- `Strict-Transport-Security: max-age=31536000` (add `includeSubDomains` only if every subdomain is HTTPS)
- `Referrer-Policy: strict-origin-when-cross-origin`
- `Permissions-Policy`: deny camera and geolocation, but allow `microphone=(self)` if the app makes voice calls
- `X-Frame-Options: SAMEORIGIN` and `Content-Security-Policy: frame-ancestors 'self'; base-uri 'self'; object-src 'none'`
  **except** on pages meant to be embedded (chat widgets, meeting embeds), which set their own `frame-ancestors`.
- A full script/style CSP needs inline-script and third-party review. Do not ship a strict one blindly.
- WebSocket upgrade responses (status 101) must be left untouched.
- Subresource Integrity cannot pin Google Fonts CSS. Self-host the fonts to clear that finding.

## 7. Speed signals
- **Render-blocking CSS:** load the built stylesheet with `media="print" onload="this.media='all'"` plus a
  `<noscript>` copy. Only touch built `/assets/*.css` links.
- **Lazy route waterfall:** HTML, entry script, route chunk, route CSS is four round trips. List the route chunk, its
  static imports and its CSS (`modulepreload` / `preload as=style`) in the HTML, inside the prerender block so other
  routes do not download them.
- **Compression:** gzip (or brotli at the proxy) the page, scripts and styles. Verify the test decompresses to the same bytes.
- **TTFB over ~0.6 s** is hosting, caching or distance, not markup. Say so; suggest edge caching of the landing HTML.
- Do not probe the session on the public landing page. An expected 401 shows up as a console error, and tools flag
  console errors. Use a readable "signed in" hint cookie (set and cleared with the real session) to skip the call.

## 8. Verify before you report
1. Build, then read the built `index.html`: word count, one `h1`, `h2`/`h3` counts, link list, `lastmod`, JSON-LD.
2. Request `/`, `/robots.txt`, `/sitemap.xml`, `/llms.txt`, `/manifest.webmanifest`, an unknown path (expect 404).
3. Check response headers on `/` and on any embeddable path.
4. Load the built page in headless Chrome (puppeteer-core with the installed Chrome) against a stand-in server and
   print console errors and failed requests. Expect none.
5. Run the repo's tests and add assertions for what you changed (the page test is the best place).

## Gotchas
- Windows checkouts often have CRLF files. Multi-line string replacements must match `\r\n`, or the edit silently
  fails. Check the line endings before scripting an edit.
- A plugin cannot nest another plugin inside its returned object: export a second plugin and register both.
- Compression middleware must be registered before the static handlers it should wrap.
- The same page HTML is served for many routes, so any per-route change (noindex, stripping prerender) happens in the
  server handler, not in the HTML file.
- Keep constants (header names and values, route roots, marker strings) in `as const` objects, not scattered literals.
- Report what you could not fix (hosting latency, missing social URLs, Google Fonts SRI) instead of faking it.
