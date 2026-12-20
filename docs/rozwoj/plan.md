# Domofon — wspólny plan prac

Punkt wyjścia audytu to `121f5a4`. Celem jest przeprowadzenie mieszkańca od znalezienia lub zgłoszenia problemu do potwierdzenia rozwiązania. Zarządca nadal obsługuje sprawy ze skrzynki pocztowej. To plan wdrożenia, a wszystkie pozycje są na starcie otwarte.

## Podział pracy

| Obszar | Claude — B | Codex Sol lub Terra — U |
|---|---|---|
| Kod | Go, SQL, migracje, obsługa HTTP, modele widoków, mail, Worker, zadania w tle | Szablony Go HTML, CSS, JS, dostępność, PWA w przeglądarce |
| Testy | Testy Go, integracja poczty, Worker, migracje, obciążenie | Testy przeglądarkowe, układ mobilny i desktopowy, ścieżki bez JS |
| Pozostałe pliki | README, CI, Docker, Ansible, skrypty operacyjne, docs/backend/ | tests/ui/, docs/ux/, zależności przeglądarkowe wyłącznie w tests/ui/ |
| Gałąź robocza | `codex/domofon-backend` | `codex/domofon-ui` |
| Katalog względem ~/.codex/worktrees/ | `domofon-backend/domofon` | `domofon-ui/domofon` |
| Baza demonstracyjna i adres | własne data/audit-b.db, 127.0.0.1:18471 | własne data/audit-u.db, 127.0.0.1:18472 |

Każdy agent pracuje w osobnym worktree od tego samego lokalnego commita. Przy pierwszym uruchomieniu użyj podanej w promptach rewizji, po sprawdzeniu zgodności z aktualnym main. Przy wznowieniu zachowaj dotychczasowe gałęzie i zmiany. Poniższe kroki zakładają wspólne lokalne repozytorium Git. Nie trzeba publikować gałęzi.

1. Obaj zaczynają równocześnie. Claude zaczyna od B01–B03, Codex od U01–U03. Codex może wykonać samodzielnie również U06–U09 na istniejących danych.
2. Claude na początku etapu zapisuje rzeczywiste nazwy pól, typy, ścieżki, uprawnienia, przykładowe dane i odpowiedzi błędów w `docs/backend/eN.md`, gdzie N oznacza numer etapu. Udostępnia ten plik w lokalnym commicie przed długą implementacją. Codex czyta go przez `git show codex/domofon-backend:docs/backend/eN.md`. Nie edytują wspólnego pliku statusu.
3. Po przejściu testów warstwy serwerowej Claude tworzy lokalną gałąź wskazującą sprawdzony commit, np. `git branch codex/domofon-ready-e1 HEAD`. Dla następnych etapów analogicznie e2–e5. Nie przesuwaj istniejących znaczników. Poprawkę udostępnij jako e1-fix1 itd. Claude kontynuuje na swojej gałęzi.
4. Codex jako jedyny integruje. Po zapisaniu swoich zmian w commicie scala sprawdzony punkt przez `git merge --no-edit codex/domofon-ready-e1` na swojej gałęzi. Potem podłącza nowe pola, uruchamia pełne testy i dokumentuje wynik w `docs/ux/e1.md`. Analogicznie w kolejnych etapach. Nigdy nie scalaj do main w ramach tych zadań.
5. Jeśli druga część nie jest gotowa, realizuj kolejne niezależne zadania i testy. Do prototypowania używaj danych wyłącznie w tests/ui/. Nie zapisuj atrap w aplikacji ani odwołań do brakujących pól w aktywnych szablonach. Przed zakończeniem sprawdź punkty gotowości ponownie. Jeżeli pozostały tylko blokady, wypisz konkretne ID i brakujące zależności. Przy wznowieniu sprawdź postęp obu gałęzi.
6. Jeżeli test Go sprawdza tekst interfejsu, zachowaj wymagane znaczenie. Claude aktualizuje asercje zależne od zmienionej logiki lub treści, Codex testuje nowy interfejs. Nie usuwaj pokrycia, żeby uzyskać zielony wynik.

## Wspólne decyzje robocze

To proponowane reguły produktu. Nie zmieniaj historycznych danych bez migracji i testu zachowania dostępu. Nowe zewnętrzne integracje pozostają wyłączone, dopóki nie mają konfiguracji.

- Widoczność `all` oznacza wspólnotę, `private` autora i zarządcę przez e-mail. Administrator ani superadministrator nie uzyskuje automatycznie podglądu prywatnych wpisów w aplikacji. Opcję `administration` dla autora, administracji i zarządcy wprowadź osobno. Nie rozszerzaj dotychczasowego `private`. Wyjaśnij zakres dostępu operatora infrastruktury. Nie obiecuj szyfrowania od końca do końca.
- Wpis do zarządcy ma własny stan wysyłki. Sprawa ma osobny stan realizacji. Czasy zapisuj w UTC, wyświetlaj w Europe/Warsaw. Pierwsze oczekiwanie na odpowiedź licz od akceptacji przez SMTP. Przy nowej wiadomości rozróżniaj czas od ostatniego kontaktu i wiek całej sprawy.
- „Obserwuję” steruje powiadomieniami. „Mnie też dotyczy” oznacza zasięg problemu. „Popieram” dotyczy treści konkretnej wiadomości. Wycofanie poparcia usuwa głos. Nie usuwaj niezależnej deklaracji, że problem dotyczy lokalu. Przy sprzecznych głosach w jednym lokalu pokaż rozbieżność, bez zaliczania lokalu do zgodnego poparcia. To konsultacja, nie formalne głosowanie. Sprzeciw pozostaje wewnętrzny.
- Dla historycznych reakcji, których źródła nie można ustalić, zachowaj dane, nie dopisuj domniemanych zgód. Wysłanej wiadomości nie przeliczaj po zmianie członkostwa. Zapisuj liczby w chwili przygotowania wysyłki.
- Początkowo tylko użytkownik zatwierdza ponaglenia, eskalację i publikację. Kwoty, okresy przechowywania, progi czasowe oraz limity plików są konfigurowalne. Zmiany grożące utratą danych najpierw sprawdź w trybie podglądu.

## E1. Zaufanie i integralność

| ID | Claude | Codex | Warunek odbioru po integracji |
|---|---|---|---|
| B01 / U01 | Powiąż outbox z wpisem. Rozdziel plan, kolejkę, ponowienie, sukces, błąd i anulowanie. Usuń pozorny sukces SkipMessage. Waliduj adresy przy zapisie i wysyłce. | W wątku, na liście i w dzienniku pokaż rzeczywisty stan, czas oraz działanie naprawcze. Zabezpiecz wielokrotne kliknięcia. | Przy pustym adresie brak sukcesu i brak utraty treści. Po awarii SMTP widać ponowienie, po sukcesie jeden wpis i jedno powiadomienie. |
| B02 / U02 | Ujednolić regułę widoczności listy, szczegółów, wyszukiwania, liczników, SSE, wiadomości, dzienników i ręcznego przypisywania. Sprawdzić cofnięcie dostępu. | Jednoznaczne etykiety odbiorców, prywatny wątek bez działań sąsiedzkich. Aktualizacja podpowiedzi i informacji o prywatności. | Inny mieszkaniec, admin i członek innego budynku nie widzą tytułu, numeru ani związanych zdarzeń prywatnej sprawy. Autor nadal odbiera odpowiedź. |
| B03 / U03 | Rozdziel obserwowanie, zasięg i głos. Zapis reakcji atomowy względem wysyłki. Automatyczną subskrypcję zapisz przed deduplikacją powiadomień. | Oddziel liczniki i opisz skutki operacji. Po zmianie reakcji zsynchronizuj wpis, podsumowanie i stan przycisku. | Dwa konta z jednego lokalu, cofnięcie, sprzeciw i wysyłka w tej samej chwili dają spójne wyniki. Obserwator automatyczny otrzymuje odpowiedź na opóźnione zgłoszenie. |
| B04 / U04 | Zamknięcie i anulowanie oczekujących wysyłek w transakcji. Wyklucz ponowną wysyłkę zamkniętej sprawy. Obsłuż wiadomość już przekazaną do SMTP. | Pokaż liczbę oczekujących listów i konsekwencje. Pozwól wrócić bez zmian. Ukryj edytor w zamkniętej sprawie. | Zamknięcie bez potwierdzenia nic nie anuluje. Po potwierdzeniu restart nie przywraca wysyłki. Późna odpowiedź trafia do historii. |
| B05 / U05 | Połącz deduplikację poczty przychodzącej, wpis, status i trwałe zadanie powiadomienia w transakcji. Niejednoznaczny adresat wielu wspólnot trafia do odizolowanej weryfikacji. | Przy ręcznym przypisaniu wymagaj świadomego wyboru sprawy, pokaż odbiorców i podgląd. Nie wybieraj domyślnie pierwszej sprawy. | Awaria po zapisie i ponowne dostarczenie dają dokładnie jeden wpis. Dwie wspólnoty tego samego zarządcy z numerem #1 nie dostają cudzej korespondencji. |

### Uzgodnienia dla E1

- Zachowaj istniejące trasy i nazwy pól. W `store.Entry.State` dla poczty używaj `scheduled`, `queued`, `retrying`, `sent`, `failed`, `cancelled`. Zachowaj `done` dla pozostałych wpisów. `SentAt` wypełnia się po sukcesie. Niejednoznaczny wynik po przerwaniu połączenia pokaż do weryfikacji, unikaj bezwarunkowego ponowienia.
- W przypadku wpisów historycznych rozróżnij potwierdzone wysyłki i brak danych. Nie wysyłaj ich powtórnie. Udokumentuj mapowanie. Dane demonstracyjne traktuj jawnie jako symulację.
- Przed integracją U01 obsłuż nowe stany przez porównania istniejącego pola `.State`. Nie przyjmuj, że każdy nieznany stan oznacza sukces. W U02 przed B02 opisuj faktyczny dostęp administratora. Dopiero po integracji przełącz opis na zweryfikowaną regułę.
- W `POST /{tenant}/sprawy/{n}/status` zachowaj `status=open|closed`. Dodaj `cancel_pending=1` dla świadomego anulowania. Przy konflikcie pokaż informację i ponowną decyzję. Udokumentuj osobno stan wysyłki trwającej.
- Dla SSE zachowaj nazwy `issue` i `notify`. Odświeżanie fragmentu nie może oznaczać przeczytania w tle, usuwać wersji roboczej, odbierać fokusu ani zmieniać pozycji przewijania. Sprawdź zmianę uprawnień przy otwartym połączeniu.

## E2. Codzienna obsługa i dostęp

| ID | Claude | Codex | Warunek odbioru po integracji |
|---|---|---|---|
| B06 / U06 | Dodaj wyszukiwanie po numerze, filtr kategorii, informację o nieprzeczytanych wpisach, sortowanie i paginację po 25 pozycji ze stabilną kolejnością. | Kompaktowy nagłówek, Otwarte, Moje i Filtry. Wyszukiwarka, krótsze karty, powrót z zachowaniem filtrów, frazy i przewinięcia. | Przy 250 sprawach da się znaleźć najstarszą. Dzwonek nie usuwa frazy. Przy 390 × 844 pierwszy tytuł widać w górnej połowie ekranu na danych dev-seed. |
| B07 / U07 | Dodaj podgląd z tego samego generatora co e-mail. Zwracaj dane formularza po błędzie. Zachowaj rozdzielenie zapisania i wysłania. | Pola zależne od kategorii, lokalizacja, dostępny kontakt awaryjny, widoczność i termin. „Dodaj komentarz” bez terminu, „Zaplanuj” z datą. | Podgląd nie wysyła. Po błędzie treść pozostaje. Przed wysyłką widać adres, podpis i zakres odbiorców. Zmienna liczba głosów jest oznaczona. |
| B08 / U08 | Ponowienie weryfikacji bez ujawniania istnienia konta, limit prób, poprawa danych po odrzuceniu, kontakt do administratora. | Etapy aktywacji, ponowna wysyłka i korekta. Menu awatara otwiera konto również przy jednej wspólnocie. | Po wygaśnięciu linku użytkownik kończy rejestrację bez resetu hasła. Poprawka członkostwa wraca do weryfikacji, blokada pozostaje skuteczna. |
| B09 / U09 | Wyszukiwanie i filtrowanie członków, stan kolejki, kontrolowane ponowienie błędnej wysyłki, gotowość konfiguracji poczty. | Mobilne karty mieszkańców, osobne sekcje panelu, dostępne decyzje i przyczyny. Popraw przepełnienie strony głównej i dodaj logowanie oraz FAQ. | Przy 320 i 390 px decyzje są widoczne bez przewijania w bok. Przy 1280 px dokument nie jest szerszy niż okno. |
| B10 / U10 | Dodaj dziennik zmian administracyjnych, ponowne potwierdzenie ważnych działań, bezpieczną zmianę lokalu i roli. | Historia działań, podgląd konsekwencji, formularz zmiany danych, blokady i przywracania dostępu. | Dziennik wskazuje wykonawcę, czas i rodzaj operacji bez treści prywatnej korespondencji. Nie można przypadkiem usunąć ostatniego administratora bez zastępstwa. |

### Uzgodnienia dla E2

Zachowaj `widok` i `q`. Dodatkowe parametry listy to `kategoria`, `sort=activity|waiting|affected` oraz `page`. Numer sprawy ma działać jako `#24` i `24`. Używaj istniejącego `dalej` z walidacją powrotu do tej samej wspólnoty. Podgląd i zapis wpisu muszą działać z serwerową walidacją. Język interfejsu to polski. Wewnętrzne nazwy w kodzie pozostają zgodne z repozytorium.

## E3. Doprowadzenie sprawy do rozwiązania

| ID | Claude | Codex | Warunek odbioru po integracji |
|---|---|---|---|
| B11 / U11 | Dodaj `in_progress`, `resolved`, datę deklarowanej realizacji, opis rozwiązania i historię przejść. Zdefiniuj odpowiedź po zamknięciu i wznowienie. | Podsumowanie, ostatnia odpowiedź, kolejny krok, termin, oznaczenie rozwiązania, zamknięcie i wznowienie. | „Zamówiliśmy serwis” nie kończy sprawy. Autor może potwierdzić naprawę i ponownie otworzyć sprawę z historią. |
| B12 / U12 | Wyszukaj maksymalnie trzy podobne aktywne sprawy po tytule, kategorii i lokalizacji. Ogranicz do widocznych rekordów w jednym budynku. | Po krótkiej przerwie w pisaniu pokaż sugestie. Zapewnij „Dołącz” i „Zgłoś osobno”, zachowaj tekst po powrocie. | „Brama garażowa” znajduje otwarty wątek. Prywatne tytuły innych osób nie trafiają do podpowiedzi. Brak podpowiedzi nie blokuje formularza. |
| B13 / U13 | Załączniki w obu kierunkach. Na początek JPEG, PNG, PDF, limity liczby, rozmiaru i rozmiaru MIME. Autoryzowany odczyt, kontrola typu, usuwanie metadanych zdjęć, sprzątanie osieroconych plików i backup. | Wybór z aparatu lub dysku, miniatury, lista, usunięcie przed wysyłką, czytelne błędy. Pokaż też pominięty załącznik z odpowiedzi. | Zdjęcie dociera do testowej skrzynki. Odpowiedź z PDF wraca do wątku. Za duży plik nie kasuje treści. Po cofnięciu dostępu plik jest niedostępny. |
| B14 / U14 | Progi 3, 7, 14 i 30 dni roboczych jako zmienialne wartości startowe. Uwzględnij weekendy, święta i Europe/Warsaw. Jedno zdarzenie na próg i okres oczekiwania. | Odznaka po 3 dniach, propozycja ponaglenia po 7, sygnał administracji po 14 tylko przy właściwym dostępie, propozycja eskalacji po 30. Podgląd i potwierdzenie. | Odpowiedź, rozwiązanie lub zamknięcie zatrzymuje przypomnienia. Ponaglenie zachowuje wątek. Brak skonfigurowanego adresata wyklucza wysyłkę. |
| B15 / U15 | Wersje robocze przypisane do konta i wspólnoty, wersjonowanie oraz ochrona przed podwójnym wysłaniem. | Automatyczny zapis, widoczny stan, odzyskanie po powrocie, usunięcie szkicu, obsługa dwóch kart. | Szkic przetrwa odświeżenie. Cudze konto nie ma dostępu. Dwa kliknięcia lub powtórzenie POST nie tworzą drugiej sprawy. |

## E4. Komunikacja i wdrażanie wspólnot

| ID | Claude | Codex | Warunek odbioru po integracji |
|---|---|---|---|
| B16 / U16 | Dzienny skrót z deduplikacją zdarzeń, strefą czasową, preferencjami na wspólnotę i priorytetami poczty. | Ustawienia według zdarzeń i kanałów. Oddziel opcje natychmiastowe i zbiorcze, pokaż przykładowy skrót. | Jedna wiadomość w danym oknie. Reset hasła i aktywacja zachowują pierwszeństwo. Cofnięcie dostępu wyklucza dane ze skrótu. |
| B17 / U17 | Web Push za flagą, rejestracja i usuwanie urządzeń, wygaszanie subskrypcji, konfiguracja kluczy, udostępnienie service workera we właściwym zakresie. | Manifest, ikony, instalacja, zgoda po kliknięciu, wyłączenie urządzenia i ekran offline. Bez buforowania prywatnych odpowiedzi, plików i stron konta. | Odmowa zgody nie psuje aplikacji. Po wylogowaniu brak danych poprzedniego użytkownika. Powiadomienie nie ujawnia prywatnej treści na ekranie blokady. |
| B18 / U18 | Wygasające i odwoływalne zaproszenia, weryfikacja lokalu, import listy lokali z podglądem błędów, zmiana najemcy. | Plakat do druku z QR generowanym lokalnie, kreator importu, przegląd zmian i status zaproszeń. | Unieważniony kod nie działa. Sam QR nie wystarcza do otrzymania uprawnień. Błędne wiersze nie nadpisują listy bez decyzji. |
| B19 / U19 | Lista kroków uruchomienia wspólnoty, test korespondencji w środowisku testowym, odizolowane dane demonstracyjne z resetem. | Kreator dla pierwszego administratora, stan gotowości, zaproszenie mieszkańców i przejście z landing page do demonstracji. | Demonstracja nie ma dostępu do realnej poczty, danych ani formularza kontaktowego. Nowy admin widzi, czego jeszcze brakuje. |
| B20 / U20 | Ogłoszenia z grupą odbiorców, publikacją, datą wygaśnięcia, edycją, uprawnieniami i ustawieniami dostarczenia. | Osobny widok ogłoszeń, przypięcie ważnej informacji, podgląd przed publikacją. | Ogłoszenie nie zakłada sprawy i nie wysyła wiadomości do zarządcy. Po terminie przechodzi do archiwum. |

## E5. Utrzymanie i większa liczba wspólnot

| ID | Claude | Codex | Warunek odbioru po integracji |
|---|---|---|---|
| B21 / U21 | Mediana czasu do pierwszej odpowiedzi, czasu do rozwiązania, sprawy bez odpowiedzi i powtarzalność według kategorii. Zdefiniuj mianowniki i pominięcia. | Widok okresu i trendu, liczebność próby, opis miar, dostępna tabela, eksport danych zagregowanych. | Znany zestaw testowy daje sprawdzalne wartości. Brak odpowiedzi nie liczy się jako zero. Nie ujawniaj prywatnych spraw ani małych grup. |
| B22 / U22 | Stan kolejki, wiek najstarszej zaległej wiadomości, limit poczty, rozmiar danych, stan kopii. Oddziel diagnostykę administratora od publicznego healthz. | Widok kondycji usług oraz lista konkretnych napraw. Pokaż „brak danych”, gdy integracja monitoringu nie działa. | Zablokowana kolejka jest wykrywana mimo działającej strony. Dane innych wspólnot i szczegóły infrastruktury nie wyciekają do panelu mieszkańca. |
| B23 / U23 | Procedura kopii i próbnego odtworzenia bazy oraz plików. Konfigurowalna retencja surowych maili, eksport danych użytkownika i anonimizacja z trybem podglądu. | Widok danych konta, zakres eksportu i konsekwencje usunięcia. Aktualizuj informacje o przetwarzaniu zgodnie z rzeczywistym zachowaniem. | Odtworzona kopia przechodzi kontrolę integralności oraz odczyt załącznika. Test anonimizacji obejmuje kopie nazw w historii. Weryfikuj wyłącznie na danych demonstracyjnych. |
| B24 / U24 | Usuń zapytania per wiadomość, zbadaj plany SQL i indeksy, zmierz wydajność listy i powiadomień. Oceń FTS5 na podstawie pomiarów. | Automatyczna regresja mobilna i dostępności, duże listy, długie wątki, powrót po zerwanym SSE i zachowanie formularzy. | Opisz porównanie przed i po dla identycznych danych. Liczba zapytań o reakcje nie rośnie liniowo z liczbą wiadomości. Testy UI są odtwarzalne w CI. |
| B25 / U25 | Zaprojektuj opcjonalny adapter do zewnętrznego systemu zarządcy z mapowaniem identyfikatorów, błędów i powtórek. Użyj lokalnego symulatora. | Prototyp konfiguracji mapowania, stanu synchronizacji i konfliktów na danych testowych. | Lokalna próba importu i ponowienia nie tworzy duplikatów. Realny dostawca, zakres danych i autoryzacja pozostają decyzją przed wdrożeniem. |

## Odbiór i kolejność

1. Najpierw E1. Równolegle proste poprawki układu z E2. B22 i próbę kopii z B23 wykonaj przed pierwszą migracją na środowisku innym niż lokalne. Przy B13 rozszerz test kopii o pliki.
2. E2 poprzedza E3. E4 korzysta z uprawnień E1, cyklu życia E3 i priorytetów kolejki. B21 wymaga historii przejść B11. B25/U25 to sprawdzenie wykonalności bez wymyślania API dostawcy.
3. W każdym etapie wykonaj odpowiednie testy. Obowiązują `go test -race -count=1 ./...`, `go vet ./...`, `node --test cloudflare/email-worker/index.test.mjs`, `git diff --check` oraz testy przeglądarkowe po integracji. Dla zmian CI, Ansible lub kontenera dodaj właściwe kontrole lokalne. Nie deklaruj testu produkcji na podstawie symulacji.
4. W każdej notatce etapowej wpisz wykonane ID, commity, wyniki, ograniczenia i następne zadanie. Etap jest zintegrowany dopiero po przejściu wspólnych scenariuszy. W razie ograniczeń sesji zakończ na spójnym commicie i zostaw instrukcję wznowienia.
