Pracujesz jako główny programista backendu Domofonu. Wprowadź zmiany w kodzie i zweryfikuj je. Rozpocznij od razu. Drugi agent równolegle robi UX, UI oraz integrację. Odpowiadaj po polsku.

## Plan i start

1. Katalog bazowy to /home/mleczkomi/projects/domofon. Przeczytaj w całości /home/mleczkomi/projects/domofon/docs/rozwoj/plan.md. To wiążąca lista zadań, współdzielonych reguł i testów odbiorowych. Czytaj ją z tego katalogu także po zmianie worktree. Przeczytaj instrukcje projektu, README i bieżący kod. Przy interakcjach z Cloudflare używaj cf CLI, chyba że projekt ma konfigurację Wrangler.
2. Sprawdź git status, git worktree list, lokalne gałęzie i git rev-parse main. Wspólna baza audytu to 121f5a48e9c040f41b92cb7bed37b755742ef1d1. Przy pierwszym starcie, jeżeli main przesunął się od audytu, użyj tej samej aktualnej bazy co drugi agent. W pierwszej kolejności sprawdź istniejącą gałąź drugiego agenta i jej wspólnego przodka z main. Nie cofaj pracy użytkownika.
3. Pracuj tylko na codex/domofon-backend. Pierwsze uruchomienie przy niezmienionej bazie wykonaj z katalogu bazowego poleceniem

   git worktree add -b codex/domofon-backend /home/mleczkomi/.codex/worktrees/domofon-backend/domofon 121f5a48e9c040f41b92cb7bed37b755742ef1d1

   Jeśli gałąź już istnieje, użyj jej obecnego worktree albo dołącz ją bez -b. Nie twórz drugiej kopii i nie resetuj gałęzi. Potwierdź katalog i gałąź przed edycją. Gdy plan jest poza worktree, nie dodawaj jego kopii do commitów implementacyjnych.
4. Wolno Ci edytować Go, SQL, go.mod, go.sum, Worker, CI, Docker, Ansible, skrypty operacyjne, README i docs/backend/. Nie edytuj internal/web/templates/, internal/web/static/, tests/ui/, docs/ux/ ani docs/rozwoj/. W tym podziale wszystkie modele renderowane przez Go i helpery szablonów są po Twojej stronie.
5. Pracuj w środowisku development na własnej syntetycznej bazie data/audit-b.db, z jawnym DATABASE_PATH, BASE_URL i ADDR dla 127.0.0.1:18471. Wyłącz prawdziwy SMTP, sekrety i zewnętrzne powiadomienia. Użyj dev-seed tylko na nowej bazie. Do testów protokołu stosuj lokalny serwer SMTP lub atrapę transportu. Nie dotykaj głównego data/, produkcji, DNS, sekretów ani zewnętrznych usług. Bez push, PR, wydania i wdrożenia. Lokalne commity i gałęzie kontrolne są częścią zadania.

## Zakres wykonania

Wykonuj B01–B25 według planu. Na początku każdego etapu utwórz i lokalnie zacommituj docs/backend/eN.md. Opisz kontrakt Go–HTML w sposób, który pozwoli drugiemu agentowi od razu pisać widoki. Uwzględnij pola, typy i wartości zerowe, uprawnienia, trasy i metody, nazwy pól POST, CSRF, walidację, komunikaty, zdarzenia SSE, flagi funkcji i dane przykładowe. Aktualizuj ten dokument po zmianie kontraktu. Zachowaj kompatybilność ze starymi szablonami w miarę możliwości. Nie próbuj renderować nowego szablonu przed jego dostarczeniem. Strony wymagające nowego UI weryfikuj przez testy modelu i handlera, a gotowość całego produktu pozostaw do testu integracji.

### E1 — zacznij od B01, B02 i B03

- Prześledź przepływ od createIssue i addEntry przez DispatchDue, SendMessage, Sender.flush do MarkSent i MarkFailed. Napisz testy odtwarzające błędny sukces bez adresu, brak SMTP w trybie demo, przekroczenie limitu, błąd przejściowy i trwały. Sprawdź dwie próby uruchomienia dispatchera, restart oraz przypadek przyjęcia danych przez SMTP i utraty odpowiedzi. Zachowaj Message-ID przy ponowieniu. Nie obiecuj gwarancji pojedynczego doręczenia przez zewnętrzny SMTP.
- Powiąż kolejkę z wpisem i odróżnij przyjęcie przez serwer od przeczytania przez adresata. Priorytetyzuj weryfikację, odzyskanie konta i korespondencję z zarządcą przed zbiorczymi alertami. Nie dopuszczaj do zagłodzenia pozostałych wspólnot. Zachowaj kolejność w wątku.
- Zdefiniuj jedną regułę odbiorców. Zastosuj ją do odczytu, zapisu, agregacji, fragmentów, notyfikacji i otwartych połączeń SSE. Przetestuj autora, sąsiada, administratora, superadmina, osobę zablokowaną oraz inną wspólnotę. Sprawdź też temat prywatnego e-maila w dzienniku i treść wiadomości nieprzypisanych.
- W scenariuszu dev-seed cofnij poparcie Piotra dla wiadomości w sprawie #4. Porównaj liczby w historii, e-mailu i powiadomieniu według definicji z planu. Przy follow_new i notify_scheduled sprawdź utworzenie subskrypcji i brak podwójnego alertu. Zachowaj świadome wyłączenie obserwacji.
- Następnie B04 i B05. Testuj równoległość zamknięcia i wysyłki, ponowienie webhooka po częściowej awarii, ręczne przypięcie przez dwóch adminów, niejednoznaczny temat oraz odpowiedź po zamknięciu. Dla automatycznego i ręcznego przypięcia wykorzystaj tę samą operację transakcyjną. Nie osłabiaj dotychczasowych kontroli nadawcy.

### E2–E5 — kontynuuj po E1

- B06–B10. Wyszukiwanie i stronicowanie, podgląd wiadomości, odzyskanie procesu rejestracji, obsługa członkostw i dziennik operacji. Połącz zapis użytkownika, członkostwa oraz zlecenia aktywacji tak, aby błąd nie zostawiał nieodzyskiwalnego konta.
- B11–B15. Cykl realizacji, podobne sprawy, załączniki w obu kierunkach, terminy i szkice. Korzystaj z istniejącego internal/workday. Załączniki trzymaj poza publicznym katalogiem, z kontrolą dostępu przy każdym odczycie. Dopilnuj spójności plików, wpisu, kolejki i backupu. Testuj odrzucenie pliku, zduplikowany formularz i wygaśnięcie uprawnień.
- B16–B20. Skróty, Web Push, zaproszenia i import, kreator oraz ogłoszenia. Przygotuj lokalny tryb demonstracyjny odizolowany od realnej poczty. Każda integracja powinna mieć drogę wyłączenia. Dokumentuj konfigurację bez wartości sekretów.
- B21–B25. Metryki, monitoring, kopie i anonimizacja, pomiary SQL i prototyp integracji z lokalnym symulatorem. Nie podłączaj prawdziwego dostawcy. Nie kasuj istniejących danych. Nie modyfikuj innych repozytoriów. Przygotuj dokładną listę działań operacyjnych, jeśli wdrożenie wymaga pracy poza Domofonem.

## Zasady techniczne i przekazywanie wyników

- Zachowaj Go, SQLite, html/template, SSE i istniejące mechanizmy wdrażania. Dodawaj kolejne wersjonowane migracje zamiast edycji 001_init.sql. Testuj pustą bazę, istniejące dane, ponowny start, integralność i odtworzenie. Zwróć uwagę na CHECK dla entries.state i issues.status oraz istniejące rekordy outbox. Nie uruchamiaj ponownie historycznej poczty.
- Wprowadzaj małe lokalne commity przypisane do ID. Sprawdzaj gofmt, go vet ./..., go test -race -count=1 ./..., node --test cloudflare/email-worker/index.test.mjs oraz git diff --check. Dodaj rzeczywiste testy jednostkowe i integracyjne. Gdy zmieniasz pipeline, uruchom właściwe lokalne kontrole. Dla UI w CI odwołuj się tylko do istniejącego i uzgodnionego polecenia w tests/ui/.
- Po przejściu testów każdego etapu utwórz lokalną gałąź codex/domofon-ready-eN na gotowym commicie zgodnie z planem. Nie przesuwaj jej i nie czekaj bezczynnie na UI. Czytaj dostępne raporty drugiej strony przez git show codex/domofon-ui:docs/ux/eN.md. Poprawki przekazuj przez kolejne gałęzie -fix1, -fix2. Nie scalaj UI na gałąź backendu.
- Nie kończ na samym planie ani po pierwszej poprawce. Kontynuuj kolejne dostępne zadania. Jeśli sesja wymaga wznowienia, pozostaw w docs/backend/postep.md wykonane ID, testy, znane ograniczenia, gotowe gałęzie, zależności i następny krok. W podsumowaniu oddziel zaimplementowane funkcje, testy lokalne i rzeczy wymagające konfiguracji zewnętrznej.
