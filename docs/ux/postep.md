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


## Wznowienie: E1 i regresja UI

- `828f49a` przywraca działania przy prywatnej zaplanowanej wiadomości; `6667f0f` rozszerza U06/U07/U24 (250 spraw, długi wątek, zerwanie SSE); `294d1b2` doprecyzowuje komunikaty wysyłki.
- `01d9be1` scala oznaczony backend `codex/domofon-ready-e1` (`2812b45`); `71110ab` podłącza interfejs U01–U05. Wyniki i blokady odbioru są w `docs/ux/e1.md`. E1 **nie jest odebrane**: wykonywany test U02 ujawnia historyczne powiadomienie administratorowi, ponadto brak kompletnego serwerowego podglądu przypisania bez JS i dla kolejki wielu wspólnot.
- Ostatnie sprawdzenie: testy Go z wyścigami, vet i testy Workera przechodzą; testy Chromium przechodzą podstawowe scenariusze i zgłaszają jeden wykonywany TODO U02 z nieudaną asercją (`1 !== 0`). Test wykorzystuje tylko nową bazę i wyłączony SMTP. W starej implementacji listy, także po E1, ponad 250 spraw daje 200 kart; najstarszą można znaleźć po frazie, paginacja zależy od E2.
- Backend udostępnił kontrakt E2 i commity robocze B06/B07, ale gałęzi `codex/domofon-ready-e2` jeszcze nie było. Nie scalono roboczego HEAD. Pierwszy następny krok: sprawdzić gotowe gałęzie i poprawki E1, zintegrować wyłącznie oznaczone punkty i usunąć TODO dopiero po przejściu asercji.


## Przejęcie prac interfejsu przez Claude (po wyczerpaniu limitu Codexa)

- Scalono `codex/domofon-ready-e5` (zawiera E2–E5) oraz `codex/domofon-ready-e5-fix1` do `codex/domofon-ui` bez konfliktów.
- Zintegrowano: potwierdzenie ważnych decyzji administratora (E2): blok „Potwierdź działanie” w `admin.html` wysyła `confirm=1`; test przeglądarkowy klika „Potwierdzam”.
  Test U02 (historyczne powiadomienie o prywatnej sprawie) przestał być TODO — backend filtruje je w `fix1`.
- Wyniki: `npm test --prefix tests/ui` — 2 przechodzą, 0 błędów; testy Go w gałęzi backendu (`-race`) przechodzą.
- **Nie zintegrowano jeszcze** (backend udostępnia tylko JSON, szablony wymagają osobnych danych widoku): U06–U08 (paginacja, podgląd, kolejka), U10–U15 (życie sprawy, załączniki, przypomnienia, szkice), U16 (ustawienia skrótu `/{t}/ustawienia/skrot`), U17 (dodano `static/sw.js` — push bez cache; brakuje manifestu i widoku zgody na powiadomienia), U18 (zaproszenia, import lokali, plakat z QR), U19 (kreator startu, demo), U20 (ogłoszenia), U21–U23 (statystyki, diagnostyka, dane konta), U25 (z symulatorem `internal/extsys`).
  Kontrakty JSON: `docs/backend/e1.md` … `e5.md` na gałęzi `codex/domofon-backend`. Każdy z tych punktów wymaga dodania do szablonu pól (lub endpointu HTML) oraz testu przeglądarkowego; nie dodano atrap.

## Kolejne wznowienie: zintegrowane E2–E5 i znane blokady

Stan powyższych historycznych wpisów zastępuje ta sekcja. Backend E2–E5 scalony w `232ae71`, poprawka prywatności powiadomień w `8f773d0`; osobne punkty gotowości E1–E5 oraz `e5-fix1` są dostępne lokalnie. Bieżące zmiany interfejsu: `eb7a8f5` U09 (AJAX Formspree `mvkrwpwv`), `5ed8734` U06–U08, `27dde45` U11, `d96d881` U12/U13, `aa376dd` U15, `cc29282` U16, `e02c76b` U17. Szczegóły i ograniczenia: `e2.md`–`e5.md`.

Wykryto błąd progów B14: sprawa bez potwierdzonej wysyłki SMTP może mieć `can_nudge=true`. Test regresji U14 wykonuje się z oznaczeniem TODO i rzeczywiście nie przechodzi asercji. Brak gotowej gałęzi z poprawką; nie prezentować ponagleń jako gotowych. Historyczny problem U02 z listą i licznikiem powiadomień przechodzi po `e5-fix1`, natomiast zastrzeżenia dotyczące dawnej poczty/dziennika z `e1.md` wymagają odrębnej weryfikacji.

Pierwszy następny krok: sprawdzić nowe gałęzie `codex/domofon-ready-*-fix*`, poprawić i usunąć TODO U14 po regresji, a równolegle kontynuować U18–U23 zgodnie z kontraktami. Nie scalać nieoznaczonego HEAD backendu. Testy wyłącznie na lokalnych syntetycznych danych; bez SMTP, bez prawdziwych zgłoszeń Formspree i bez wdrożenia.

Aktualnie dostępne są także: U10 historia i edycja lokalu/roli z potwierdzeniem; U18 tworzenie, status i unieważnianie zaproszeń oraz zachowanie kodu w rejestracji; U19 lista gotowości; U21 tabela miar i CSV; U22 diagnostyka; U23 eksport JSON. Są to części odpowiednich zadań, a nie odbiór całych etapów. U18 wymaga jeszcze plakatu QR i interfejsu zmiany najemcy, U19 kreatora i demo, U20 interfejsu ogłoszeń, U21 trendu, U23 samoobsługowej anonimizacji; U25 pozostaje prototypem. Porównanie i dalszy zakres zapisano w notatkach etapowych.

### Ostatnia weryfikacja

Na stanie interfejsu `0066af2`: `go test -race -count=1 ./...`, `go vet ./...`, testy Workera i `git diff --check` przeszły. `npm test --prefix tests/ui`: dwa testy przechodzą, jeden wykonywany TODO U14 nie przechodzi asercji (`can_nudge=true` bez potwierdzenia SMTP); kod wyjścia test runnera dla TODO wynosi 0 i nie oznacza odbioru tego scenariusza. Przeglądarka przetestowała też zaproszenie (utworzenie, walidacja bez JS, unieważnienie), import z błędnym wierszem, stan gotowości, diagnostykę, statystyki i eksport danych. `f4355ee` dokumentuje ryzyko globalnej podmiany tekstu w anonimizacji B23; tej operacji nie wystawiono w UI. Zewnętrznych usług Formspree i push nie testowano przez rzeczywistą wysyłkę. Przed kolejnymi zmianami ponownie sprawdzić oznaczone poprawki backendu.

## Kolejne wznowienie — lokalny interfejs U18–U21

Brak nowych `codex/domofon-ready-*-fix*`; backend nadal na `7047124`, a `e5-fix1` był już scalony. Dodano lokalny kod QR i wydruk ogólnego zaproszenia (test rzeczywistego odczytu), test poczty z potwierdzeniem i czytelnym stanem symulacji, dostępny z menu widok ogłoszeń oraz porównanie statystyk z poprzednim okresem. Dokładne ograniczenia i następne kroki są w `e4.md` i `e5.md`.

Dodatkowe blokady backendu: B18 powinno odrzucać potwierdzenie zmiany najemcy po zmianie listy dotkniętych osób; B20 powinno obsłużyć odnośniki HTML z powiadomień i zachować możliwość pracy bez JS; B21 nie powinno zwracać administratorowi liczby prywatnych spraw ani liczebności chronionych grup w JSON/CSV. B14 oraz ryzyko globalnej podmiany tekstu w B23 pozostają otwarte. Nie udostępniono działań zmiany najemcy ani anonimizacji przed usunięciem tych ryzyk.

W ponownym przeglądzie B02 znaleziono dwie dodatkowe ścieżki wymagające filtracji serwerowej: numer prywatnej sprawy w JSON kolejki oraz liczba prywatnych spraw osoby w odpowiedziach JSON podglądu blokady/odblokowania (HTML pokazuje neutralny opis). Szczegóły są w `e1.md`; maskowanie tytułu nie rozwiązuje pierwszego problemu.

U09/U10: panel wyszukuje mieszkańców z filtrem i stronicowaniem; zablokowane konto można przywrócić po serwerowym potwierdzeniu. Test dwóch sesji sprawdza utratę i odzyskanie dostępu. Formularze wymagające JS są ukrywane bez JS, a strona podaje wyjaśnienie.

### Wynik ostatniej weryfikacji

Na gałęzi `codex/domofon-ui` powstały lokalne commity `9a89299`, `f22d0e2`, `2eb2eb0`, `08ee507` oraz notatki; `d6a8f38` dodaje syntetyczne regresje B02. Nie pojawił się nowy punkt `-fix`. `go test -race -count=1 ./...`, `go vet ./...`, testy Workera i `git diff --check` przeszły. Chromium sprawdziło m.in. drukowany QR i jego odczyt, zaproszenie adresowane bez plakatu, zmianę stanu konta w dwóch sesjach, symulowany test poczty, ogłoszenia i zachowanie dopisywanego tekstu, porównanie okresów i szerokość 320 px.

Zestaw UI zwraca kod 0, ale ma **cztery wykonywane, niezaliczone TODO**: B14 `can_nudge=true` bez potwierdzonego SMTP; B02 numer prywatnej sprawy w kolejce; B02 `mark_sent` dla cudzego prywatnego wpisu zwraca 200; B02 podgląd blokady ujawnia liczbę prywatnych spraw. Regresje działają wyłącznie na tymczasowej bazie; operacja oznaczenia dostarczenia nie wysyła wiadomości. Wymagają oznaczonego punktu poprawki backendu i ponownego uruchomienia jako zwykłych testów.

## Stan końcowy po przejęciu (Claude)

Scalone: `codex/domofon-ready-e5-fix2` i `-fix3` (poprawki B02/B14/B18/B19/B20/B21/B23). Wszystkie wcześniejsze TODO w `tests/ui/ui.test.cjs` zostały usunięte — testy przechodzą jako zwykłe (12 zaliczonych, 0 błędów, 0 TODO).
Dodane w interfejsie: powiadomienia o ogłoszeniach prowadzą do `/ogloszenia` (`Notification.Path`); zmiana najemcy lokalu w panelu (podgląd, token, potwierdzenie, obsługa `preview_changed`); samoobsługowe usunięcie konta w `/konto` (hasło, podgląd skutków, zaznaczenie zrozumienia; bez JS sekcja ukryta); przycisk „Wypróbuj demo” tylko przy `DEMO_ENABLED=1`.
Niezrobione / poza zakresem: U25 pozostaje prototypem (`tests/ui/prototyp-integracji.html`) — `internal/extsys` nie jest podłączony do tras HTTP, bo żaden dostawca nie jest wybrany. Kreator startu (U19) korzysta z listy gotowości i testu poczty; osobnego wieloetapowego kreatora nie zbudowano.

## Weryfikacja po przejęciu i poprawa widoku konta

Claude zachował wcześniejsze zmiany w `97685fe`, scalił backendowe poprawki `5b90dc7`, `0dc0d2d` i `950c10c`, a następnie podłączył zmiany interfejsu w `56a8d76`. Gałęzie gotowości i worktree backendu zostały usunięte; ich scalone commity są w historii `codex/domofon-ui`. Nie wykonywano ponownego scalania ani wdrożenia. Przed dalszą integracją ponownie sprawdzić nowe oznaczone punkty.

`8317544` przenosi eksport danych i usuwanie konta z głównego widoku do ustawień konta, a każdą z operacji do osobnej zwijanej sekcji. Dla superadministratora interfejs nie pokazuje niedostępnej operacji usunięcia. Lista wspólnot pozostaje na pierwszym ekranie; ustawienia i eksport są dostępne także bez JavaScriptu. Zmiana hasła w formularzu unieważnia podgląd usunięcia, a niepewny wynik żądania nie zachęca do bezwarunkowego ponowienia. Widok sprawdzono w Chromium na 1280 i 390 px w ciemnym motywie, także dla superadministratora i bez JS.

Weryfikacja B14 po poprawce Claude’a ujawniła dodatkowy przypadek błędnej kolejności dat potwierdzeń — opis i wykonywany TODO są w `e3.md`. Do czasu poprawki nie prezentujemy liczby dni ze starego pola listy. Zestaw UI zwraca kod 0, ale ten jeden TODO ma nieudaną asercję; nie jest to pełne zaliczenie B14.

Dodatkowa regresja B23: przy imiennikach `Łukasz Żak` i `łukasz żak` przejęta poprawka nie wykrywa kolizji wielkości polskich liter i zmienia cudzy wpis. Po odtworzeniu na bazie syntetycznej w lokalnym interfejsie zastąpiono samoobsługowe usuwanie ścieżką kontaktu w ustawieniach; bezpośrednie API nadal wymaga poprawki backendu. Test jest wykonywanym TODO, podobnie jak regresja kolejności B14. Szczegóły: `e5.md`.

### Końcowa weryfikacja wznowienia

Widok konta i ustawień sprawdzono w Chromium na syntetycznych danych w ciemnym motywie, na 1280 i 390 px, także dla superadministratora i bez JavaScriptu. Eksport jest w zwijanej sekcji ustawień; w miejscu usuwania jest tymczasowo kontakt w sprawie danych z powodu odtworzonego błędu B23. Poprawki są lokalne (`8317544`, `bfad524`, `3d68fcf`); nie wykonano wdrożenia.

Na aktualnym kodzie przeszły `go test -race -count=1 ./...`, `go vet ./...`, testy Workera i `git diff --check`. Zestaw Chromium: 13 zaliczonych, 2 wykonywane i niezaliczone TODO (B14 kolejność potwierdzeń oraz B23 polskie litery imienników). Kod wyjścia test runnera dla TODO wynosi 0 i nie oznacza usunięcia tych błędów. Bezpośrednie API anonimizacji nadal wymaga poprawki backendu; UI samoobsługowego usunięcia pozostaje wyłączone.

## Wiadomości inicjowane przez zarządcę

Scalono lokalny interfejs z aktualnym `main`. Wdrożono tworzenie widocznej dla mieszkańców sprawy z nowej, podpisanej wiadomości z dokładnie skonfigurowanego adresu zarządcy, jeśli pasuje ona do jednej wspólnoty. Odpowiedzi w tym wątku są dopisywane do sprawy; nierozpoznane i niejednoznaczne wiadomości wymagają weryfikacji. Członek wspólnoty może osobno włączyć obserwowanie nowych wiadomości zarządcy i e-maile albo obserwować pojedynczą sprawę. Administrator może odpowiedzieć zarządcy w tym samym wątku. Migracja 007 zachowuje ustawienia powiadomień jako dobrowolne.

Poprawiono kolejność potwierdzeń B14 i porównanie zarejestrowanych imienników w B23; obie regresje są zwykłymi testami, bez TODO. Ograniczenia anonimizacji swobodnych wzmianek i wyłączona ścieżka samoobsługowa pozostają opisane w `e5.md`.

Weryfikacja lokalna: `go test -race -count=1 ./...`, `go vet ./...`, testy Workera i `git diff --check` zakończyły się poprawnie. Chromium: 15 testów, 0 błędów, 0 TODO. Dodatkowe testy poczty z detektorem wyścigów sprawdziły subskrypcje, niejednoznaczność i podpis, duplikaty, odpowiedź administratora w wątku oraz załącznik. Nie wykonano wdrożenia ani pusha.

## Integracja E6 i weryfikacja produkcji

Punkt `codex/domofon-ready-e6` (`0ec4df5`) zintegrowano lokalnie z `codex/domofon-ui`. Serwerowy podgląd przypisania wiadomości działa także bez JavaScriptu; powstała dostępna dla superadministratora kolejka wielu wspólnot z obowiązkowym wyborem i podglądem, a serwer sprawdza listę kandydatów. Samoobsługowe usunięcie konta wróciło do ustawień: hasło, podgląd, potwierdzenie i wyjaśnienie, że wzmianki w cudzych tekstach mogą pozostać. Bez JS podany jest kontakt. Przy przeglądzie E6 dodatkowo zawężono czyszczenie poczty systemowej do własnego adresata, by nie zmieniać wiadomości wysłanych innym osobom.

Dodano widok lokalnego symulatora U25, dostępny wyłącznie poza produkcją po `EXTSYS_ENABLED=1`, również bez JS. Import jest ograniczony do wspólnoty i atomowo zapisuje zdarzenie, odpowiedź oraz zadanie powiadomienia; identyfikatory są stabilne po restarcie symulatora. Zdarzenia oczekujące w pamięci symulatora nie przetrwają restartu: nie jest to rzeczywista integracja z dostawcą. U14 pokazuje w szczegółach sprawy czas od potwierdzonego doręczenia i umożliwia podgląd oraz potwierdzenie ponaglenia lub eskalacji; funkcja tego widoku wymaga JS. Stan realizacji i adresaci są ponownie weryfikowani przez backend w chwili operacji.

Odczyt produkcyjnej bazy wyłącznie w trybie do odczytu wykazał zero wspólnot, wiadomości zarządcy i subskrypcji. `/healthz` zgłaszał `ok` dla wersji `202612201250`. Nie potwierdzono rzeczywistego odbioru wiadomości ani powiadomień: do tego potrzebne są produkcyjna wspólnota, jej prawdziwy skonfigurowany adres zarządcy, odbiorca i wiadomość testowa. Nie tworzono danych produkcyjnych ani nie wysyłano poczty.

Otwarte w pełnym planie pozostają m.in. pełny audyt dostępności U24 oraz produkcyjne sprawdzenie poczty i push. Nie należy traktować symulatora lub testu lokalnego jako potwierdzenia ich działania w usługach zewnętrznych.

Testy lokalne: `go test -race -count=1 ./...`, `go vet ./...`, testy Workera i `git diff --check` przeszły. Po uzupełnieniu kolejki uruchomiono ponownie jej testy Go z detektorem wyścigów wraz z testami prywatności, symulatora i nowej poczty. Chromium: 18 testów, 0 błędów, 0 TODO; obejmują podgląd ponaglenia i eskalacji, usunięcie konta, kolejkę wielu wspólnot oraz symulator bez JS. Nie wysłano zmian do repozytorium zdalnego ani nie wdrożono ich na produkcję.

U19: lista gotowości prowadzi przez kolejne rzeczywiste kroki, pokazuje ich stan i odsyła do właściwych formularzy; nie zmienia konfiguracji bez osobnego zapisu. U14: administrator może w ustawieniach wspólnoty skonfigurować cztery progi oraz opcjonalny adres eskalacji. Po zapisaniu ustawień stan gotowości można pobrać ponownie. Ponowiony zestaw Chromium: 19 testów, 0 błędów; testuje także kreator i zapis progów bez JS. Testy Go z wyścigami dla gotowości i testu poczty przeszły.
