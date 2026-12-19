# Domofon

Sprawy wspólnoty mieszkaniowej do zarządcy, z odpowiedziami w jednym miejscu.
Mieszkańcy zgłaszają sprawy przez stronę, aplikacja wysyła je e-mailem do zarządcy,
odbiera jego odpowiedzi i powiadamia autora oraz obserwujących (e-mail, na żywo na stronie).
Zarządca niczego nie instaluje: pisze i odpowiada ze swojej skrzynki.

- `domofon.mleczki.pl/` – strona sprzedażowa z formularzem kontaktowym (Formspree),
- `domofon.mleczki.pl/<wspólnota>` – np. `/slowackiego2`: rejestracja, sprawy, ustawienia, panel admina.

Go 1.27, SQLite (`modernc.org/sqlite`, bez CGO), `chi`, `html/template`, odświeżanie na żywo przez
Server-Sent Events (bez bibliotek JS). Jeden statyczny plik binarny z wbudowanymi szablonami.

## Jak to działa

```
mieszkaniec ──► Domofon ──SMTP (mikr.us Outsider)──► zarządca
                   ▲                                    │ odpowiada „Odpowiedz”
                   │ webhook (HMAC)                     ▼
         Cloudflare Email Worker ◄── Cloudflare Email Routing (catch-all *@domofon.mleczki.pl)
```

- **Konta**: jedno konto na e-mail, członkostwo osobno w każdej wspólnocie (lokal, rola: właściciel /
  mieszkaniec / oba). Rejestracja → potwierdzenie e-maila (link 24 h) → akceptacja administratora wspólnoty.
- **Sprawy**: tytuł, kategoria, treść, widoczność (wszyscy mieszkańcy albo tylko autor i zarządca).
  Autor pisze do zarządcy; sąsiedzi komentują i klikają „Mnie też dotyczy” (liczba lokali trafia do maili).
- **Wątek mailowy**: list do zarządcy ma `Message-ID` `<slug.nr.mID.token@domofon.mleczki.pl>`,
  `Reply-To` `s.slug.nr.token@domofon.mleczki.pl` i temat `[Nazwa wspólnoty #nr] …`. Token to HMAC
  (`APP_SECRET`), więc adresu nie da się zgadnąć. Odpowiedź jest dopasowywana po adresie, potem po
  `In-Reply-To`/`References`, na końcu po temacie.
- **Kto może odpowiadać**: tylko adresy zarządcy danej wspólnoty i domeny z listy, z poprawnym podpisem
  DKIM domeny nadawcy (sprawdzanym w aplikacji). Reszta trafia do „Nieprzypisanych” w panelu admina
  albo jest pomijana. Cytowana historia i podpis są ucinane.
- **Powiadomienia**: dzwoneczek przy każdej sprawie; autor, komentujący i popierający obserwują
  automatycznie; opcja „obserwuj każdą nową sprawę”. Na stronie zawsze (licznik i komunikat na żywo),
  e-mailem według ustawień.
- **Poczta wychodząca** idzie przez kolejkę `outbox` w SQLite (ponowienia z odstępem, dzienny limit
  `MAIL_DAILY_LIMIT`), więc restart nie gubi wiadomości.

## Uruchomienie lokalne

```bash
go run ./cmd/domofon dev-seed      # wspólnota /slowackiego2, konta *@example.com (hasło w cmd/domofon/devseed.go)
go run ./cmd/domofon serve         # http://localhost:8080
go test -race ./...
node --test cloudflare/email-worker/index.test.mjs
```

Bez `SMTP_HOST` e-maile są tylko wypisywane w logu.

## Konfiguracja (zmienne środowiskowe)

| Zmienna | Domyślnie | Opis |
|---|---|---|
| `APP_ENV` | `development` | `production` wymaga `APP_SECRET`, `SMTP_HOST`, `EMAIL_WEBHOOK_SECRET` |
| `ADDR` | `:8080` | adres nasłuchu |
| `BASE_URL` | `http://localhost:8080` | publiczny adres, np. `https://domofon.mleczki.pl` |
| `DATABASE_PATH` | `data/domofon.db` | plik SQLite (w kontenerze `/data/domofon.db`) |
| `APP_SECRET` | – | min. 32 znaki; podpisuje tokeny w adresach odpowiedzi (zmiana = stare wątki trafiają do „Nieprzypisanych”) |
| `MAIL_DOMAIN` | host z `BASE_URL` | domena adresów `sprawy@`, `s.…@` i `Message-ID` |
| `MAIL_FROM` / `MAIL_FROM_NAME` | `sprawy@MAIL_DOMAIN` / `Domofon` | nadawca |
| `SMTP_HOST`, `SMTP_PORT`, `SMTP_USER`, `SMTP_PASSWORD`, `SMTP_TLS` | –, `465`, `MAIL_FROM`, –, `implicit` | mikr.us Outsider: `outsider.mikr.us`, 465, TLS od początku (`starttls`/`none` dla innych, np. Mailpit) |
| `MAIL_DAILY_LIMIT` | `300` | limit wysyłek na dobę |
| `EMAIL_WEBHOOK_SECRET` | – | min. 32 znaki, ten sam co `WEBHOOK_SECRET` Workera |
| `CONTACT_FORM_ENDPOINT` | formularz Formspree | adres formularza na stronie głównej |
| `TURNSTILE_SITE_KEY`, `TURNSTILE_SECRET_KEY` | – | Cloudflare Turnstile przy rejestracji (opcjonalnie) |

## Komendy administracyjne

```bash
domofon superadmin do@example.com "Imię" "Nazwisko"          # konto zarządzające wszystkimi wspólnotami (drukuje hasło tymczasowe)
domofon tenant-create slowackiego2 "Słowackiego 2" r.gibala@administrator24.pl administrator24.pl
domofon tenant-admin slowackiego2 admin@example.com          # po rejestracji tej osoby we wspólnocie
domofon backup /data/kopia.db                                 # spójna kopia bazy (VACUUM INTO)
```

W kontenerze: `docker exec domofon domofon tenant-create …`.

## Poczta: mikr.us Outsider + Cloudflare

1. **Outsider (tylko wysyłka)**: konto `sprawy@domofon.mleczki.pl` dla domeny `domofon.mleczki.pl`;
   hasło do `SMTP_PASSWORD`. Rekordy SPF/DKIM, które poda Outsider, dodaj w Cloudflare.
2. **Cloudflare DNS** dla `domofon.mleczki.pl` (MX domeny `mleczki.pl` w Zoho zostają bez zmian):
   - `A`/`AAAA` (proxy) na serwer mikr.us,
   - `MX` i `TXT` Email Routing (dodaje je włączenie Email Routing dla subdomeny),
   - `TXT` SPF łączący Cloudflare (odbiór) i Outsidera (wysyłka), DKIM Outsidera,
   - `_dmarc.domofon` `v=DMARC1; p=quarantine; rua=…`.
3. **Email Routing**: adres docelowy zapasowy (zweryfikowany), reguła **catch-all → Worker `domofon-email`**.
4. **Worker** (`cloudflare/email-worker`): `npx wrangler secret put WEBHOOK_SECRET`,
   `npx wrangler secret put FALLBACK_ADDRESS`, `npx wrangler deploy`. Albo automatycznie z
   `.github/workflows/email-worker.yml` (sekrety `CLOUDFLARE_API_TOKEN`, `CLOUDFLARE_ACCOUNT_ID`,
   zmienna repo `DEPLOY_EMAIL_WORKER=true`). Gdy aplikacja nie przyjmie listu, Worker przekazuje go na
   `FALLBACK_ADDRESS`, więc nic nie ginie.
5. Przed startem: krótki list do zarządcy z prośbą o dodanie `sprawy@domofon.mleczki.pl` do zaufanych nadawców.

## Wdrożenie

- Obraz: tag `v*` → `ghcr.io/mleczakm/domofon:<tag>` (`.github/workflows/release.yml`).
- Kontener: wolumen `/data`, port 8080, zdrowie: `GET /healthz` (baza, ostatnia wysyłka i odbiór).
- Backup: cel baktime w `mleczakm/backup` (pliki: spójna kopia SQLite z `/data`).
- Status: wpis w `.upptimerc.yml` w `mleczakm/infrastructure-status` na `https://domofon.mleczki.pl/healthz`.

## Do zrobienia

- Ansible/routing w `infrastructure-mikrus`, cel backupu, wpis statusu.
- Web push (PWA), skrót dzienny e-maili, załączniki (zdjęcia) w sprawach i w odpowiedziach zarządcy.
