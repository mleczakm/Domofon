# Postęp backendu

Gałąź robocza: `codex/domofon-backend` (worktree `~/.codex/worktrees/domofon-backend/domofon`).
Baza wyjściowa: `121f5a4`. Nic nie jest wdrożone ani wypchnięte.

## Wykonane

| Etap | ID | Stan | Uwagi |
|---|---|---|---|
| E1 | B01 | gotowe | stany wysyłki, kolejka powiązana z wpisem, klasyfikacja błędów SMTP, walidacja adresów, brak pozornego sukcesu |
| E1 | B02 | gotowe | jedna reguła widoczności (autor + brak dostępu admina do prywatnych), SSE, powiadomienia, dziennik |
| E1 | B03 | gotowe | rozdzielone: obserwuję / dotyczy mnie / popieram; liczby lokali; atomowość z wysyłką |
| E1 | B04 | gotowe | zamknięcie z potwierdzeniem w transakcji, odpowiedź po zamknięciu |
| E1 | B05 | gotowe | poczta przychodząca w jednej transakcji, zadania `jobs`, izolacja niejednoznacznych listów |
| E2 | B06 | gotowe | lista: `q` (`24`/`#24`), `kategoria`, `sort`, `page` (25/str.), nieprzeczytane per sprawa, `dalej` tylko w obrębie wspólnoty |
| E2 | B07 | gotowe | `POST /sprawy/podglad`, `/sprawy/{n}/podglad` z tego samego generatora co e-mail; 422 z `Data.Draft` / JSON po błędzie |
| E2 | B08 | gotowe | rejestracja w jednej transakcji, ponowienie linku bez ujawniania kont (3/h), korekta po odrzuceniu, blokada skuteczna, kontakt z administratorem |
| E2 | B09 | gotowe | lista członków (JSON), kolejka wysyłki, kontrolowane ponowienie, raport gotowości poczty |
| E2 | B10 | gotowe | dziennik zmian, `confirm=1` dla ważnych działań z podglądem skutków, zmiana lokalu/roli, ostatni administrator |
| E3 | B11 | gotowe | statusy `in_progress`/`resolved`, termin deklarowany, opis rozwiązania, potwierdzenie przez autora, historia przejść (`issue_transitions`), reguły odpowiedzi i nowej wiadomości po rozwiązaniu |
| E3 | B12 | gotowe | `GET /sprawy/podobne` (max 3, tylko otwarte i widoczne), pole `location` w sprawie, podglądzie i mailu |
| E3 | B13 | gotowe | załączniki JPEG/PNG/PDF w obu kierunkach, usuwanie EXIF, autoryzowany odczyt, `multipart` do zarządcy, pominięte pliki z odpowiedzi, sprzątanie, backup plików |
| E3 | B14 | gotowe | progi 3/7/14/30 dni roboczych (konfigurowalne), jedno zdarzenie na próg i okres, ponaglenie i eskalacja jako propozycje z potwierdzeniem |
| E3 | B15 | gotowe | szkice per konto i wspólnota z wersjami (409 przy dwóch kartach), token `submission` — powtórzony POST tworzy jedną sprawę/wpis |

## Gałęzie gotowe dla UI

* `codex/domofon-ready-e1` — kontrakt: `git show codex/domofon-backend:docs/backend/e1.md`.
* `codex/domofon-ready-e2` — kontrakt: `git show codex/domofon-backend:docs/backend/e2.md`.
* `codex/domofon-ready-e3` — kontrakt: `git show codex/domofon-backend:docs/backend/e3.md`.

## Testy (E1–E3)

`gofmt`, `go vet ./...`, `go test -race -count=1 ./...`, `node --test cloudflare/email-worker/index.test.mjs`, `git diff --check` — zielone. Dev-seed na `data/audit-b.db` (127.0.0.1:18471, bez SMTP) uruchomiony ręcznie: wiadomości `simulated`.

Migracje: `002_e1.sql` (przebudowa `entries`/`outbox`), `003_e2.sql` (addytywna: `admin_log`, `throttle`, `memberships.resubmitted_at`),
`004_e3.sql` (przebudowa `issues` z nowymi statusami i kolumnami, `issue_transitions` z jednym wierszem startowym na sprawę, `attachments`, `reminders`, `drafts`, `submissions`, kolumny `tenants.reminder_days`/`escalation_email`).
Sprawdzone na pustej bazie, na kopii `data/audit-b.db` (stan 002 → 004: 4 sprawy zachowane, `integrity_check` ok, `foreign_key_check` puste) oraz w `store_test` (przebudowa tabeli z danymi, restart, FK włączone po migracji).

## Ograniczenia E2–E3

* Trasy JSON bez szablonów HTML: podgląd wiadomości, kolejka, gotowość, skutki, lista członków, dziennik zmian, przypomnienia, szkice, załączniki,
  lista oczekujących (dziennik użyje `admin_log.html`, gdy UI go doda).
* Szablony nie czytają jeszcze `Data.Draft`, `Data.Confirm`, `pendingData`, `Data.StatusForm`, `Data.History`, `Entry.Attachments`,
  `Issue.WaitingDays/WaitingLevel`, `Data.Token` (pole `submission`).
* Blokada konta nie wycofuje zaplanowanych wiadomości zablokowanej osoby (skutki to opisują).
* PDF: metadane **nie są usuwane** (są odrzucane pliki z aktywną treścią); obrazy inline w mailach od zarządcy są ignorowane.
* Ponaglenie i eskalacja nigdy nie wychodzą same — wymagają `confirm=1`; bez `escalation_email` eskalacja jest niemożliwa.
* Powiadomienia o progach są tylko w aplikacji (bez maila); zbiorczy mail dobowy to B16.

## Do ustawienia poza Domofonem (E3)

* `FILES_DIR` (opcjonalnie): domyślnie `files/` obok bazy, czyli w tym samym wolumenie Dockera. Backup bazy **musi** objąć też ten katalog
  (`domofon backup <ścieżka>` robi kopię bazy i `<ścieżka>.files/`).
* Per wspólnota (panel administratora): adres eskalacji i ewentualnie własne progi — bez adresu eskalacja jest wyłączona.

## Następny krok

E4: B16 (zbiorczy mail dobowy) → B17 (Web Push za flagą) → B18 (zaproszenia/import) → B19 (kreator, demo) → B20 (ogłoszenia). Najpierw `docs/backend/e4.md`.


## E4 – stan częściowy (B16–B18 gotowe lokalnie, B19–B20 do zrobienia)

- B16 (skrót dzienny) – commit `ea58ac7`; B17 (Web Push) – `4bf190d`; B18 (zaproszenia, import lokali, zmiana najemcy) – ostatni commit w gałęzi.
- Migracja `005_e4.sql` (addytywna): `memberships.digest/digest_hour/invitation_id`, `digest_items`, `push_subscriptions`, `invitations`, `units.label`.
- Do zrobienia: B19 (start wspólnoty, test poczty, demo), B20 (ogłoszenia), potem E5 (B21–B25). Gałąź `codex/domofon-ready-e4` jeszcze NIE utworzona.
- Ops: `WEBPUSH_ENABLED=1`, `VAPID_PUBLIC_KEY`/`VAPID_PRIVATE_KEY`/`VAPID_SUBJECT` (`domofon vapid-keys`); `static/sw.js` musi dodać UI.
- Pełny `go test -race ./...` dla E4 nie był jeszcze uruchamiany.
