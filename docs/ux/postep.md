# Postęp interfejsu — wznowienie

Gałąź `codex/domofon-ui`, worktree `/home/mleczkomi/.codex/worktrees/domofon-ui/domofon`, baza `121f5a48e9c040f41b92cb7bed37b755742ef1d1`. Nie scalono nic do main ani nie wdrożono aplikacji. Główny checkout i jego nieśledzone dokumenty pozostawiono bez zmian.

## Lokalne commity

- `c7dae59` — niezależne części U01–U09: lista, nawigacja, formularze i widoki mobilne, ostrzeżenia zgodne ze starym serwerem.
- `2ad186b` — części U07, U08 i U24: walidacja i zestaw testów przeglądarkowych.
- `017c2b7` — części U01, U04, U24 i U25: blokada powtórnego kliknięcia, testy i lokalny prototyp mapowania.
- `47c77b3` — część U01/U24: etykiety dziennika i test zdarzenia SSE bez utraty treści.

To nie jest odbiór całych zadań ani integracja etapów. Kontrakt `docs/backend/e1.md` jest dostępny na `codex/domofon-backend` (odczytano commit `7c579bf`), ale podczas ostatniego sprawdzenia nie było gałęzi `codex/domofon-ready-*`. Nie scalono nieoznaczonego HEAD backendu.

## Sprawdzenie

- `go test -race -count=1 ./...`, `go vet ./...`, `node --test cloudflare/email-worker/index.test.mjs`, `git diff --check` i `npm test --prefix tests/ui`: przeszły na tej bazie.
- Chromium na syntetycznej, tymczasowej bazie: 320, 390, 768 i 1280 px; jasny i ciemny motyw, symulowane powiększenie, menu z klawiatury, lista, wyszukiwanie i obserwacja z zachowaniem frazy, utworzenie zaplanowanej sprawy, zamknięcie, dwie sesje, dostęp oczekujący, niedostępność prywatnej sprawy innego mieszkańca, mobilne decyzje administratora, podstawowa lista bez JS, zachowanie treści i fokusu po zdarzeniu SSE oraz prototyp U25. Test sam uruchamia serwer na 127.0.0.1:18472 z nową bazą, bez SMTP; instrukcja w `tests/ui/README.md`.
- Przed zmianami na 390 × 844 strona główna miała scrollWidth 431 px przy clientWidth 390 px, a pierwszy tytuł listy był na 617 px. Po zmianach odpowiednio 390/390 px i 336 px. Zrzuty syntetycznych danych są lokalnie w `/tmp/domofon-ui/`, nie są wersjonowane.
- SSE tymczasowo pokazuje komunikat o zmianie zamiast pobierać fragment: obecny backend oznacza przy pobraniu fragmentu powiadomienia jako przeczytane. Nie testowano jeszcze ponownego połączenia po utracie uprawnień ani integracji SMTP; tryb bez SMTP jest symulacją. Zabezpieczenie wielokrotnego kliknięcia po stronie przeglądarki nie zastępuje idempotencji serwera.

## Pozostałe prace i pierwszy krok

1. Sprawdzić `git branch --list 'codex/domofon-ready-*'` i ewentualne poprawki `-fixN`. Po zatwierdzonym E1 scalić tylko oznaczony commit, sprawdzić kontrakt i historię, podłączyć faktyczne pola `Delivery`, liczniki, operacje naprawy, potwierdzenie anulowania i podgląd przypisania. Zweryfikować prywatność B02 i dopiero wtedy zmienić obecne opisy administratora. Przywrócić bezpieczne odświeżanie fragmentu SSE. Uruchomić wszystkie wymagane testy oraz wspólne scenariusze i zapisać `docs/ux/e1.md`.
2. U01–U05 pozostają częściowe do B01–B05. U06–U09 pozostają częściowe do B06–B09 (m.in. paginacja, podgląd, aktywacja, kolejka i rzeczywiste uprawnienia). U10–U23 wymagają odpowiednich kontraktów B10–B23; nie dodano aktywnych widoków z wymyślonymi danymi. U24 wymaga dalszej regresji, m.in. dużych danych, długich wątków, zerwania SSE oraz kompleksowej dostępności i scenariuszy bez JS. U25 ma tylko lokalny prototyp, wymaga B25 i testu symulatora.
3. Powtórzyć analogicznie integrację gotowych etapów E2–E5 i poprawki; nie oznaczać symulacji jako wysyłki ani prototypu jako działającej usługi.
