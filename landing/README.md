# ocapps landing

Static marketing site for the ocapps suite (OpenCloud files, Agenda, Contacts, ocnews, ocnotes, ocphotos), published at https://ocapps.cloudless.club/.

No build step: plain HTML, CSS and JavaScript.

| File | Purpose |
|---|---|
| `index.html` | Page. English is the source language, every translatable node carries `data-i18n` |
| `styles.css` | Tokens, layout, responsive rules and reduced-motion handling |
| `i18n.js` | ES/EN dictionary, including the six migration sources |
| `app.js` | Language switch, migration tabs, app tabs with autoplay, hero photo rotation |
| `assets/photo-*.webp` | Sample photos (AI-generated, no real people) |
| `og.png` | 1200x630 social preview |
| `favicon.svg`, `robots.txt`, `sitemap.xml` | Icons and SEO |

## Local preview

```
python3 -m http.server 8080
```

Open http://127.0.0.1:8080/.

## Deploy

The site is served by Caddy in the cloudless container (`/opt/ocapps-web/public`), behind the public IP of that container. Copy the directory contents there and reload Caddy:

```
tar -czf ocapps-landing.tgz -C landing .
scp ocapps-landing.tgz root@nodo2.domatix.cloud:22222:/root/
ssh -p 22222 root@nodo2.domatix.cloud 'pct push 2111 /root/ocapps-landing.tgz /tmp/ocapps-landing.tgz'
ssh -p 22222 root@nodo2.domatix.cloud 'pct exec 2111 -- tar -xzf /tmp/ocapps-landing.tgz -C /opt/ocapps-web/public'
ssh -p 22222 root@nodo2.domatix.cloud 'pct exec 2111 -- caddy reload --config /etc/caddy/Caddyfile'
```

Visits are counted with Umami and GoatCounter, without cookies. The Content-Security-Policy of the site must allow `https://stat.domatix.com` and `https://stats.ocapps.cloudless.club` in `script-src` and `connect-src`, or the browser blocks the counters.

The Caddy block sets `Cache-Control: no-cache` on HTML and one week on `assets/`. Bump the `?v=` of `styles.css`, `i18n.js` and `app.js` in `index.html` when they change, so returning visitors get the new copy.

## Adding a language

1. Add the language object in `i18n.js` with the same keys as `en`.
2. Add a button in the `.langs` group of `index.html`.
3. Extend the accepted values in `initLang()` (`app.js`).

The language is stored in `localStorage` under `ocapps-lang` and falls back to the browser language.
