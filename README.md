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
         Cloudflare Email Worker ◄── Cloudflare Email Routing (reguła sprawy@domofon.mleczki.pl)
```

- **Konta**: jedno konto na e-mail, członkostwo osobno w każdej wspólnocie (lokal, rola: właściciel /
  mieszkaniec / oba). Rejestracja → potwierdzenie e-maila (link 24 h) → akceptacja administratora wspólnoty.
- **Sprawy**: tytuł, kategoria, treść, widoczność (wszyscy mieszkańcy albo tylko autor i zarządca).
  Autor pisze do zarządcy; sąsiedzi komentują i klikają „Mnie też dotyczy” (liczba lokali trafia do maili).
- **Opóźniona wysyłka**: wiadomość do zarządcy wychodzi domyślnie od razu; autor może ją opóźnić o 1, 3,
  12 lub 24 h albo wysłać o 8:00 następnego dnia roboczego (bez weekendów i świąt ustawowych). Domyślny
  wybór może zmienić admin wspólnoty. Przy opóźnieniu mieszkańcy dostają powiadomienie
  i mogą ją poprzeć (lokal doliczany do „Sprawę popiera N lokali”) albo zgłosić sprzeciw z powodem
  (widzą go autor i sąsiedzi, zarządca nie). Autor albo admin może wysłać wcześniej lub wycofać.
- **Wątek mailowy**: list do zarządcy ma `Message-ID` `<slug.nr.mID.token@domofon.mleczki.pl>`,
  `Reply-To` `sprawy@domofon.mleczki.pl` i temat `[Nazwa wspólnoty #nr] …`. Token to HMAC
  (`APP_SECRET`), więc identyfikatora nie da się podrobić. Odpowiedź jest dopasowywana po
  `In-Reply-To`/`References`, a gdy klient pocztowy je zgubi, po numerze w temacie.
- **Kto może odpowiadać**: tylko adresy zarządcy danej wspólnoty i domeny z listy, z poprawnym podpisem
  DKIM domeny nadawcy (sprawdzanym w aplikacji). Reszta trafia do „Nieprzypisanych” w panelu admina
  albo jest pomijana. Cytowana historia i podpis są ucinane.
- **Nowe wiadomości od zarządcy**: samodzielny e-mail z dokładnie skonfigurowanego adresu zarządcy,
  z poprawnym podpisem DKIM i jednoznacznie przypisaną wspólnotą, tworzy sprawę widoczną dla mieszkańców.
  Odpowiedzi w tym wątku są dopisywane do tej sprawy; administrator wspólnoty może odpisać zarządcy.
  Niejednoznaczne wiadomości i odpowiedzi na nierozpoznane wątki wymagają ręcznej weryfikacji.
- **Powiadomienia**: dzwoneczek przy każdej sprawie; autor, komentujący i popierający obserwują
  automatycznie; opcja „obserwuj każdą nową sprawę”. Na stronie (licznik i komunikat na żywo) i e-mailem
  według ustawień; nowe wiadomości od zarządcy oraz zaplanowane i wysłane wiadomości do zarządcy mają osobne przełączniki.
- **Poczta wychodząca** idzie przez kolejkę `outbox` w SQLite (ponowienia z odstępem, dzienny limit
  `MAIL_DAILY_LIMIT`), więc restart nie gubi wiadomości. Kolejka jest powiązana z wpisem: wiadomość do zarządcy
  ma stan `scheduled` → `queued` → (`retrying`) → `sent` | `failed` | `cancelled`, a `sent` znaczy „serwer SMTP
  przyjął” (nie „przeczytał”). Weryfikacja i reset hasła wychodzą przed korespondencją z zarządcą, ta przed
  powiadomieniami; wspólnoty biorą kolejkę na zmianę, a listy jednego wątku wychodzą po kolei. Gdy połączenie
  urwie się po przekazaniu treści, a odpowiedzi nie ma (też po restarcie w trakcie wysyłki), wiadomość czeka na
  sprawdzenie przez człowieka, zamiast wyjść drugi raz. Bez `SMTP_HOST` (rozwój) wysyłka jest tylko symulowana i tak
  oznaczona.
- **Prywatność**: sprawa „tylko autor i zarządca” jest niewidoczna dla innych mieszkańców, administratora i
  superadministratora (lista, szukanie, liczniki, powiadomienia, zdarzenia na żywo, dziennik poczty).
  Operator infrastruktury ma dostęp do bazy; treści nie są szyfrowane od końca do końca.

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
| `EMAIL_WEBHOOK_SECRET` | – | min. 32 znaki, ten sam co `WEBHOOK_SECRET` Workera (Ansible ustawia oba) |
| `APP_VERSION` | `dev` | wersja zwracana przez `/healthz` (ustawia wdrożenie) |
| `CONTACT_FORM_ENDPOINT` | formularz Formspree | adres formularza na stronie głównej |
| `TURNSTILE_SITE_KEY`, `TURNSTILE_SECRET_KEY` | – | Cloudflare Turnstile przy rejestracji (opcjonalnie) |
| `SUPERADMIN_EMAIL`, `SUPERADMIN_NAME` | – | konto zarządzające wszystkimi wspólnotami, zakładane przy starcie (patrz niżej) |

## Pierwsze uruchomienie i nowe wspólnoty

1. Przy starcie aplikacja zakłada konto `SUPERADMIN_EMAIL` (jeśli go nie ma) z prawami do wszystkich
   wspólnot i wysyła na ten adres link do ustawienia hasła (ważny 3 dni; później nowy przez `/haslo`).
   Istniejące konto dostaje tylko uprawnienia, bez maila. Kolejne starty niczego nie wysyłają.
2. Po zalogowaniu `/konto` pokazuje wszystkie wspólnoty i formularz **Nowa wspólnota** (nazwa, adres
   strony, e-mail i domena zarządcy). Po założeniu przechodzisz do panelu wspólnoty: lista lokali,
   dodatkowe adresy zarządcy, domyślny termin wysyłki.
3. Pierwsza osoba, która zarejestruje się we wspólnocie, trafia do akceptacji superadmina (dopóki
   wspólnota nie ma własnego admina). W panelu wspólnoty: **Akceptuj**, potem **Nadaj admina**.
   Admin może nadawać i odbierać uprawnienia innym (sobie odebrać nie może).
4. Hasło zmienisz po zalogowaniu na `/konto/haslo` (inne urządzenia zostają wylogowane).

## Komendy administracyjne (zapas, przez `docker exec domofon domofon …`)

```bash
domofon superadmin do@example.com "Imię" "Nazwisko"          # konto zarządzające wszystkimi wspólnotami (drukuje hasło tymczasowe)
domofon tenant-create slowackiego2 "Słowackiego 2" r.gibala@administrator24.pl administrator24.pl
domofon tenant-admin slowackiego2 admin@example.com          # po rejestracji tej osoby we wspólnocie
domofon backup /data/kopia.db                                 # spójna kopia bazy (VACUUM INTO)
```

W kontenerze: `docker exec domofon domofon tenant-create …`.

## Wdrożenie (CI + Ansible)

Jak w kiddo: każdy zielony push na `main` kończy się w CI release'em z tagiem daty `RRRRMMDDGGMM`
(Europe/Warsaw). CI od razu uruchamia na tym tagu `.github/workflows/deploy.yml` (tagi utworzone przez
`GITHUB_TOKEN` same nie uruchamiają workflow, więc nie trzeba osobnego `PAT_TOKEN`). Ręcznie wypchnięty
tag też się wdraża, a uruchomienie wdrożenia na starszym tagu to powrót do poprzedniej wersji.
Wdrożenie buduje obraz `ghcr.io/mleczakm/domofon:<tag>` i uruchamia `ansible/deploy.yml`, który przy
każdym wdrożeniu doprowadza wszystko do stanu z repozytorium:

1. **mikr.us**: kontener `domofon` (wolumen `domofon-data`, port `[IPv6]:8089`), czeka na `/healthz` z nową wersją.
2. **Cytrus**: `domofon.mleczki.pl` → port 8089 (API `api.mikr.us/domain`).
3. **Cloudflare DNS**: `A` na Cytrus przez proxy, DMARC, DKIM Outsidera (gdy uzupełnisz
   zmienne repozytorium `OUTSIDER_DKIM_SELECTOR`/`OUTSIDER_DKIM_VALUE`), SPF łączący Cloudflare i Outsidera.
4. **Email Worker** `domofon-email`: kod z `cloudflare/email-worker`, adres webhooka i sekrety
   `WEBHOOK_SECRET` (= `EMAIL_WEBHOOK_SECRET` aplikacji) oraz `FALLBACK_ADDRESS` w jednym uploadzie.
5. **Email Routing**: włączony tylko dla subdomeny (MX `mleczki.pl` w Zoho bez zmian) i jedna reguła
   `sprawy@domofon.mleczki.pl` → Worker. Bez reguły catch-all, więc inne subdomeny (np. radzymin) są nietknięte.
6. Sprawdzenie przez Cytrus i publiczny adres, że `/healthz` zwraca wersję z tagu.

Sekrety ustawisz skryptem `scripts/setup-secrets.sh`; skąd wziąć każdy z nich: [docs/sekrety.md](docs/sekrety.md).

Tagi i release'y powstają zawsze; samo wdrożenie włącza zmienna repozytorium `DEPLOY_PRODUCTION=true`. Sekrety (repozytorium lub środowisko `production`):

| Sekret | Skąd |
|---|---|
| `SSH_PRIVATE_KEY`, `MIKRUS_SSH_HOST`, `MIKRUS_SSH_PORT`, `MIKRUS_IPV6` | jak w radzymin |
| `CYTRUS_API_TOKEN` | klucz API mikr.us |
| `CLOUDFLARE_API_TOKEN` | Zone: DNS Edit, Email Routing Rules Edit, Zone Settings Edit; Account: Workers Scripts Edit, Email Routing Addresses Read |
| `APP_SECRET`, `EMAIL_WEBHOOK_SECRET` | losowe, min. 32 znaki |
| `SMTP_PASSWORD` | hasło konta `sprawy@domofon.mleczki.pl` w Outsiderze |
| `EMAIL_FALLBACK_ADDRESS` | zweryfikowany adres docelowy Email Routing na listy, których aplikacja nie przyjmie |
| `SUPERADMIN_EMAIL` | Twój adres: konto superadmina z linkiem do ustawienia hasła (imię i nazwisko: zmienna repo `SUPERADMIN_NAME`) |
| `TURNSTILE_SITE_KEY`, `TURNSTILE_SECRET_KEY` | opcjonalnie |

Ręcznie zostaje tylko: konto `sprawy@domofon.mleczki.pl` w Outsiderze (hasło do `SMTP_PASSWORD`, rekord
DKIM do zmiennych `OUTSIDER_DKIM_SELECTOR`/`OUTSIDER_DKIM_VALUE`) i krótki list do zarządcy z prośbą o dodanie tego adresu do zaufanych.

Lokalnie: `cd ansible && ansible-galaxy collection install -r requirements.yml && ansible-lint deploy.yml`.

- Backup: cel baktime w `mleczakm/backup` (pliki: spójna kopia SQLite z wolumenu `domofon-data`).
- Status: wpis w `.upptimerc.yml` w `mleczakm/infrastructure-status` na `https://domofon.mleczki.pl/healthz`.

## Do zrobienia

- Cel backupu w `mleczakm/backup`, wpis statusu w `mleczakm/infrastructure-status`.
- Web push (PWA), skrót dzienny e-maili, załączniki (zdjęcia) w sprawach i w odpowiedziach zarządcy.
