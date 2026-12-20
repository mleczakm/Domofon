Jesteś programistą interfejsu i integratorem Domofonu. Zaimplementuj zmiany w kodzie, uruchom aplikację i sprawdź ją w przeglądarce. Odpowiadaj po polsku. Claude równolegle programuje backend. Nie czekaj na niego przed rozpoczęciem.

## Uruchomienie

1. Przeczytaj w całości /home/mleczkomi/projects/domofon/docs/rozwoj/plan.md. To wiążąca lista zadań, reguł i scenariuszy odbioru. Czytaj ją z tego katalogu także po zmianie worktree. Sprawdź instrukcje projektu, README, cmd/domofon/devseed.go, internal/web/render.go, szablony, CSS, JS i istniejące testy Go. Przy interakcjach z Cloudflare używaj cf CLI, chyba że projekt ma konfigurację Wrangler. Do prac nad interfejsem nie potrzebujesz dostępu do produkcji.
2. Z katalogu /home/mleczkomi/projects/domofon sprawdź git status, git worktree list, lokalne gałęzie i git rev-parse main. Wspólna baza audytu to 121f5a48e9c040f41b92cb7bed37b755742ef1d1. Jeżeli main przesunął się od audytu, dobierz aktualną bazę wspólną z Claude’em, sprawdzając jego gałąź i wspólnego przodka z main. Zachowaj zmiany użytkownika.
3. Pierwsze uruchomienie przy niezmienionej bazie wykonaj poleceniem

   git worktree add -b codex/domofon-ui /home/mleczkomi/.codex/worktrees/domofon-ui/domofon 121f5a48e9c040f41b92cb7bed37b755742ef1d1

   Jeżeli worktree już istnieje, wznów w nim pracę. Jeśli istnieje sama gałąź, dołącz ją bez -b. Po utworzeniu dołącz worktree do czatu przez create_attachment zgodnie z instrukcjami środowiska. Sprawdź katalog oraz gałąź przed edycją. Nie zmieniaj głównego checkoutu.
4. Edytuj tylko internal/web/templates/, internal/web/static/, tests/ui/ i docs/ux/. Nie zmieniaj kodu Go, SQL, Workera, CI, Ansible ani wspólnego planu. Jedynym wyjątkiem są opisane niżej lokalne scalenia sprawdzonych commitów Claude’a do własnej gałęzi. Nie wykonuj push, PR, wydania, wdrożenia ani merge do main.
5. Ustaw APP_ENV=development, DATABASE_PATH na własne data/audit-u.db, ADDR=127.0.0.1:18472 i BASE_URL=http://127.0.0.1:18472. Wyłącz realny SMTP, Turnstile, konfigurację superadmina i zewnętrzne wysyłki. Użyj dev-seed wyłącznie na nowej bazie. Nie korzystaj z danych głównego checkoutu. Przebuduj i uruchom ponownie Go po zmianach w osadzonych szablonach lub plikach statycznych. Nie wysyłaj formularza Formspree.

## Co masz wykonać

Realizuj wszystkie U01–U25 z planu. Zachowaj polski język, turkusowy akcent, tryb jasny i ciemny, lekkie strony renderowane przez serwer i dotychczasowy sposób obsługi poczty przez zarządcę. Bez migracji do SPA. Używaj semantycznego HTML, działających formularzy z CSRF, responsywnego CSS i niewielkiego JS. Nie dodawaj rozbudowanego systemu komponentów bez potrzeby.

### Pierwsza seria niezależna od backendu

- Zrób pomiary i zrzuty widoków przed zmianami. Zacznij od U01–U03 na istniejących polach. Obsłuż jawnie stany wpisu określone w planie, w tym brak potwierdzenia. Rozdziel odbiorców i obie liczby lokali. Nie pokazuj mocniejszych gwarancji prywatności, niż daje aktualny serwer. Ukrycie przycisku nie realizuje kontroli dostępu. Sprawdź U04 i U05 w zakresie już dostępnych operacji. Pozostałe warunki zweryfikuj po scaleniu E1.
- Od razu przejdź do niezależnych części U06–U09. Wykorzystaj obecną listę i formularze. Kierunek widoku mobilnego pokazuje opcjonalna makieta /home/mleczkomi/.codex/visualizations/2026/12/19/01a290ad-ac39-72c2-84ab-235c79b96278/domofon-telefon.html. Jeśli jest niedostępna, stosuj poniższy opis. To odniesienie dla układu. Zachowaj wszystkie prawdziwe działania, dane i uprawnienia.
- Nagłówek ma zawierać rozpoznawalny znak Domofonu, nazwę wspólnoty, dzwonek i dostępne menu konta. Zachowaj przejście do ustawień, panelu administratora, listy wspólnot, zmiany hasła i wylogowania. Uwzględnij sytuację, w której /konto przekierowuje do jedynej wspólnoty. Zapewnij obsługę klawiaturą i zamykanie menu.
- Na liście umieść tytuł i „Nowa sprawa” blisko siebie, potem wyszukiwanie, „Otwarte”, „Moje” i „Filtry”. W filtrach zachowaj zaplanowane, obserwowane, oczekujące i zamknięte. Wybrany filtr ma być widoczny po zwinięciu. Zachowaj wpisany tekst, widok i pozycję po włączeniu obserwacji oraz powrocie ze sprawy. Bez ukrywania ważnych funkcji. Nowe sortowanie, kategorie i paginację włącz po B06.
- Karta sprawy ma eksponować tytuł, stan, ostatnią odpowiedź lub następny termin. Ogranicz liczbę równocześnie widocznych etykiet. Udostępnij szczegóły i dzwonek z opisem dla czytnika ekranu. Na telefonie umieść obserwowanie i dołączenie nad długą historią.
- Formularz wpisu ma zmieniać etykietę i pola po przełączeniu komentarza, e-maila i opóźnienia. Wyjaśniaj, kto zobaczy treść. Nie usuwaj tekstu przy odświeżeniu SSE. Po błędzie przenieś fokus do czytelnego komunikatu, połącz błędy z polami. Funkcje podstawowe zachowaj bez JS.
- Zmień mobilne tabele administratora na czytelne karty. Nie duplikuj identyfikatorów i formularzy. Pokaż wszystkie decyzje oraz ostrzeżenie o nieznanym lokalu bez przewijania w bok. Przy ręcznym przypisywaniu poczty wymagaj wyboru, zachowaj możliwość pominięcia listu.
- Na stronie głównej dodaj logowanie, FAQ i czytelne rozróżnienie mieszkańca od osoby wprowadzającej wspólnotę. Napraw faktyczną przyczynę przepełnienia ukrytego inputu _gotcha. Nie usuwaj pułapki antyspamowej ani nie przykrywaj błędu globalnym overflow-x:hidden. Nie wymyślaj cen, opinii ani działających integracji.

### Kolejne serie, w tym dalszy rozwój

- U10–U15. Panel historii, obsługa danych mieszkańców, cykl rozwiązania sprawy, podobne zgłoszenia, zdjęcia i PDF, ponaglenia oraz szkice. Dostarcz stany ładowania, błędu, pustej listy, braku uprawnień i powodzenia. Sprawdź wysyłkę bez załącznika i po odrzuceniu pliku. Zadbaj o odzyskanie edytowanej treści po błędzie. Nie zapisuj prywatnej korespondencji w trwałym ogólnodostępnym magazynie przeglądarki.
- U16–U20. Ustawienia kanałów oraz skrótów, PWA i zgoda push po świadomym działaniu, zaproszenia QR z wydrukiem, import mieszkańców i lokali zgodny z udostępnionym kontraktem, uruchamianie wspólnoty, demonstracja i ogłoszenia. W trybie offline nie pokazuj prywatnych danych po zmianie konta. Nie włączaj niedziałających odnośników, pustych ekranów ani niezrealizowanych obietnic.
- U21–U25. Statystyki z opisem zakresu danych, dostępna tabela, diagnostyka, eksport i anonimizacja, testy dużych list i zerwanego SSE. Prototyp integracji z zarządcą pozostaw w lokalnym trybie demonstracyjnym. Nie prezentuj fikcyjnego dostawcy jako dostępnej usługi.

## Integracja bez wzajemnego nadpisywania

Ty odpowiadasz za integrację. Co etap sprawdź git branch --list 'codex/domofon-ready-*' oraz git show codex/domofon-backend:docs/backend/e1.md, potem analogicznie e2–e5. Nie zakładaj, że druga gałąź już istnieje. Odczyt kontraktu nie wymaga zmiany Twojego worktree. Nie wprowadzaj odwołań do brakujących pól w aktywnych szablonach Go.

Gdy Claude oznaczy etap jako gotowy, zweryfikuj historię gałęzi i własny czysty stan po lokalnym commicie. Scalaj na codex/domofon-ui wyłącznie oznaczone punkty, np. git merge --no-edit codex/domofon-ready-e1. Nie scalaj przypadkowego HEAD backendu. Potem podepnij rzeczywiste dane, uruchom testy i zapisz wynik w docs/ux/e1.md. W przypadku błędu serwera udokumentuj scenariusz, oczekiwany i faktyczny wynik, ID oraz wymaganą zmianę. Sprawdź późniejsze gałęzie -fixN. Nie usuwaj cudzej pracy ani nie rozwiązuj konfliktów w ciemno.

Jeśli kontraktu jeszcze nie ma, pracuj nad pozostałymi niezależnymi częściami, testami i lokalnymi scenariuszami w tests/ui/. Gdy pozostały tylko niezrealizowane zależności, sprawdź gałęzie ponownie i podaj listę blokad. Nie oznaczaj prototypu ani testu na danych zastępczych jako gotowej integracji.

## Testy i oddanie pracy

- Przygotuj odtwarzalny zestaw Playwright w tests/ui/ z instrukcją, lokalnie ograniczonym serwerem i syntetycznymi danymi. Trzymaj zależności testowe poza aplikacją. Sprawdź 320, 390, 768 i 1280 px, jasny i ciemny motyw, długie nazwy, klawiaturę, powiększenie, tryb bez JS i dwie równoczesne sesje. Nie ograniczaj weryfikacji do zrzutów.
- Sprawdź stronę główną, rejestrację, dostęp oczekujący, wyszukiwanie, dzwonek, tworzenie i zamykanie sprawy, reakcję, formularze administratora oraz alerty. Użyj ról dostępnych w dev-seed. Mierz scrollWidth i clientWidth, położenie pierwszego tytułu oraz widoczność decyzji w panelu. Porównaj wyniki przed i po. Zrzuty umieszczaj lokalnie poza śledzonymi plikami, bez danych rzeczywistych.
- Po każdym scaleniu wykonaj go test -race -count=1 ./..., go vet ./..., node --test cloudflare/email-worker/index.test.mjs, git diff --check i własny zestaw przeglądarkowy. Zachowaj testy dotychczasowego zachowania i zgłoś zmiany wymagające korekt asercji Go u Claude’a.
- Rób małe lokalne commity z ID. Kontynuuj przez wszystkie dostępne etapy. W docs/ux/postep.md zostaw podsumowanie, zintegrowane commity, testy, oczekujące ID i pierwszy następny krok. Na końcu podaj nazwę gałęzi z połączonym kodem i wskaż, które scenariusze faktycznie przeszły. Nie publikuj zmian.
