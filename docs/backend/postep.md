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


## E4 – gotowe (B16–B20), E5 – gotowe (B21–B25)

| ID | Commit | Uwagi |
|---|---|---|
| B16 | ea58ac7 | skrót dzienny |
| B17 | 4bf190d | Web Push; `static/sw.js` dostarcza UI |
| B18 | 9e403fb | zaproszenia, import lokali, zmiana najemcy |
| B19 | 638d810 | lista startowa, test poczty, demo |
| B20 | d074738 | ogłoszenia |
| B21 | (stats) | statystyki, mianowniki, ukrywanie małych grup |
| B22 | 230729a | diagnostyka administratora |
| B23 | (privacy) | `restore-check`, retencja surowej poczty, eksport, anonimizacja |
| B24 | d641df2 | stała liczba zapytań dla wątku, raport `wydajnosc.md`, FTS5 niewdrożony |
| B25 | (extsys) | adapter + symulator; brak podłączenia do działającej aplikacji |

Gałęzie gotowe: `codex/domofon-ready-e1` … `-e4`, `-e5` (po przejściu testów). Migracje: 005_e4, 006_e5 (addytywne).
Testy: `go vet ./...`, `go test -race -count=1 ./...`, `node --test cloudflare/email-worker/index.test.mjs`, `git diff --check` — przechodzą na ostatnim commicie etapu.

### Ograniczenia
- B20: awaria między zmianą stanu na `published` a rozesłaniem nie ponawia rozsyłki.
- B21: czas liczony zegarowo (nie w dniach roboczych); sprawy prywatne wyłączone z miar.
- B23: anonimizacja zastępuje pełne imię i nazwisko w tekstach; inne odmiany (np. samo imię) mogą zostać w treści wpisów. Eksport nie obejmuje plików załączników.
- B24: FTS5 nie wdrożony (pomiar: ~30 ms na 5000 spraw). Nie wykonano testu obciążenia wielu wspólnot.
- B25: tylko symulator; wybór dostawcy, zakres danych i autoryzacja to decyzja przed wdrożeniem.

### Do zrobienia poza Domofonem (ops)
- `FILES_DIR` i katalog `<kopia>.files` w kopiach zapasowych; harmonogram `domofon backup` + `domofon restore-check` (B22/B23 przed pierwszą migracją na środowisku nielokalnym).
- `WEBPUSH_ENABLED=1`, `VAPID_PUBLIC_KEY`, `VAPID_PRIVATE_KEY`, `VAPID_SUBJECT` (`domofon vapid-keys`); `static/sw.js` w UI.
- `DEMO_ENABLED=1` (opcjonalnie), `RAW_MAIL_RETENTION_DAYS` (domyślnie 90), adres eskalacji każdej wspólnoty, Worker i `EMAIL_WEBHOOK_SECRET`.

## Poprawka `codex/domofon-ready-e5-fix2` (zgłoszenia z przeglądu UI)

| Zgłoszenie | Zmiana |
|---|---|
| B02: kolejka ujawnia numer cudzej prywatnej sprawy; `mark_sent`/`resend` działały na cudzym prywatnym wpisie | `GET /{t}/admin/kolejka`: pozycje cudzych spraw prywatnych są pomijane (JSON: `hidden` = ich liczba, bez żadnej identyfikacji; liczniki `failed`/`unsure` obejmują wszystko). `POST /{t}/admin/kolejka/{id}/ponow` na cudzym prywatnym wpisie → 404. Autor obsługuje swój wpis w sprawie, jak dotąd. |
| B02: podgląd blokady/odblokowania podaje liczbę prywatnych spraw | `consequences` liczy tylko sprawy widoczne dla sąsiadów; o prywatnych nie ma słowa. |
| B14: `can_nudge=true` bez potwierdzonej wysyłki | Okres oczekiwania zaczyna się dopiero od wiadomości ze `state='sent'` i `delivery` innym niż `simulated`/`unknown`; bez niej sprawa nie jest „oczekująca” (`waiting=false`, `level=0`, `can_nudge=false`). Dawny fallback na `created_at` usunięty. **Uwaga:** dane dev z `delivery='simulated'` nie wywołują już przypomnień. |
| B18: potwierdzenie zmiany najemcy z nieaktualnego podglądu | Podgląd (409 `confirm_required`) zwraca `token`; `confirm=1` wymaga `token` z podglądu. Zmieniona lista osób lub brak tokenu → 409 `preview_changed` + nowy podgląd i token. |
| B20: odnośniki HTML do ogłoszeń | `GET /{t}/ogloszenia` i `/{t}/ogloszenia/{id}` bez `Accept: application/json` zwracają stronę HTML (`templates/announcements.html`, minimalna; Codex może ją przestylować), działa bez JS. `store.Notification.Path(slug)` daje cel powiadomienia (sprawa lub ogłoszenia) — szablon powiadomień powinien go użyć zamiast `/sprawy/{{.Number}}` (dla ogłoszeń `Number=0`). |
| B19: flaga demo dla landing page | `View.DemoEnabled` (z `DEMO_ENABLED`). |
| B21: liczba prywatnych spraw i rozmiary chronionych grup | Usunięto `excluded.private`. Ukryta miara (`suppressed`) ma `n=0`, `denominator=0`; „pozostałe” bez liczby spraw; `unanswered` ma `suppressed` i zerowe liczby przy mianowniku < 5. |
| B23: globalna podmiana tekstu przy anonimizacji | Podmiana tylko całych słów (nie w odmianie ani w nazwisku podwójnym), w wpisach autora pełna i skrócona forma; w cudzych tekstach, powiadomieniach i poczcie tylko pełne imię i nazwisko i tylko gdy nikt inny nie ma tego samego imienia i nazwiska. Podgląd zwraca `texts.entries`, `texts.notifications`, `texts.outbox` (liczba zmienianych wierszy) zamiast `entries.body`/`outbox`. |

Testy regresji: `TestQueueViewControlledRetryAndPrivacy`, `TestBlockPreviewDoesNotRevealPrivateIssues`, `TestSilenceIsNotCountedWithoutConfirmedDelivery`, `TestAnnouncementLinksOpenAReadablePageWithoutScript`, `TestAnonymizationDoesNotRewriteMentionsOfNamesakes`, rozszerzone `TestMetricsKnownDataset` i test zmiany najemcy.

## Poprawki z `docs/ux/postep.md` (gałąź `codex/domofon-ready-e6`)

| Zgłoszenie | Zmiana |
|---|---|
| B05 (e1.md pkt 3–4): podgląd przypisania poczty i tryb bez JS | Przypięcie e-maila (`POST /{t}/admin/poczta/{id}` i `POST /konto/poczta/{id}`) wymaga świeżego podglądu **tej samej** sprawy z **tą samą** liczbą odbiorców (ważny 30 min, per osoba, trzymany w pamięci serwera). Bez niego: JSON 409 `{"error":"preview_required","preview":"<url>"}`, bez JSON — przekierowanie 303 na stronę podglądu. `GET /{t}/admin/poczta/{id}/podglad?issue=N` i nowe `GET /konto/poczta/{id}/podglad?tenant=slug&issue=N` zwracają JSON (domyślnie, także dla `fetch` z `*/*`) albo stronę HTML `mail_preview.html` (gdy `Accept` zawiera `text/html`): treść, odbiorcy i formularz „Przypnij i powiadom”. Dotychczasowy JS (`app.js`) działa bez zmian: pobiera podgląd przed wysłaniem formularza. |
| B02 (e1.md pkt 2): stara poczta bez flagi prywatności | Dziennik poczty (`RecentMail`) ukrywa także wiersze bez flagi, których temat lub treść zawierają numer `#N` prywatnej sprawy tej wspólnoty (zachowawczo). Wiersz zostaje jako „(prywatna wiadomość do zarządcy)” — test planu o obecności wiersza i brak treści są zgodne. |
| B23: swobodne wzmianki przy anonimizacji | Domyślnie zmieniane są tylko własne teksty osoby (wpisy autora, jego wiadomości do zarządcy, maile systemowe z jego imieniem). Wzmianki w cudzych wpisach, powiadomieniach i listach do zarządcy zmienia tylko `POST /{t}/admin/czlonkowie/{id}/anonimizuj` z `mentions=1` i tylko gdy żadne inne konto nie ma tego samego imienia i nazwiska (porównanie Unicode bez względu na wielkość liter). Podgląd zwraca `texts.*` (własne) i `mentions.*` (możliwe do zmiany). Samoobsługowe `POST /konto/usun` nigdy nie rusza cudzych tekstów — **można je bezpiecznie udostępnić w UI**. |
| B25/U25: sterowanie symulatorem z przeglądarki | Za flagą `EXTSYS_ENABLED=1` (domyślnie wyłączona; bez niej `404 {"error":"disabled"}`): `GET /{t}/admin/integracja` (stan i powiązania), `POST …/integracja/wyslij` (`issue`=numer), `POST …/integracja/importuj`, `POST …/integracja/symuluj` (`fail=temporary|permanent|lost` albo `ext_id`+`event_id`+`note` jako odpowiedź „zarządcy”). Tylko lokalny symulator, żaden dostawca nie jest kontaktowany; wysyłka jest idempotentna, sprawy prywatne nie opuszczają systemu (422 `fail`). |

Testy: `TestTwoCommunitiesOfOneManagerDoNotSwapMail` (podgląd wymagany), `TestMailLogHidesOldMailThatNamesAPrivateIssue`, `TestMentionsInOtherPeoplesTextsChangeOnlyWhenAskedFor`, `TestExternalSystemSimulatorIsOffByDefaultAndIdempotentWhenOn`.
Do zrobienia po stronie UI: formularz bez JS dla przypięcia i tak trafi na stronę podglądu (szablon `mail_preview.html` jest minimalny); przycisk samoobsługowego usunięcia konta można przywrócić; opcjonalnie strona dla `/admin/integracja`.
