# Testy interfejsu

Wymagane: Go, Node.js, Python 3 (standardowy moduł sqlite3) i Chromium. `npm ci --prefix tests/ui`, następnie `npm test --prefix tests/ui`. Opcjonalnie `CHROMIUM_PATH` wskazuje przeglądarkę. Port 127.0.0.1:18472 musi być wolny. Test buduje aplikację, uruchamia ją z nową tymczasową bazą dev-seed, bez SMTP i usług zewnętrznych, a po teście usuwa bazę. Nie używa danych produkcyjnych. Zestaw tworzy również 250 syntetycznych spraw i 120 wpisów w tymczasowej bazie oraz restartuje serwer, by sprawdzić ponowne połączenie SSE.

`prototyp-integracji.html` jest samodzielną makietą U25 na danych testowych, bez dostawcy i bez połączenia sieciowego. Przycisk sprawdza duplikat i konflikt mapowania w pamięci karty; nie jest implementacją synchronizacji backendu.

Testy przechwytują żądania formularza kontaktowego, generują i odczytują lokalny kod QR zaproszenia, sprawdzają wydruk oraz pracę na telefonie. Scenariusze ogłoszeń używają wyłącznie powiadomień w aplikacji; test poczty działa w trybie symulacji. Wykonywane TODO U14 i U02 dokumentują błędy progów ponagleń oraz prywatności kolejki i podglądu skutków, opisane w `docs/ux/e3.md` i `docs/ux/e1.md`. Kod wyjścia test runnera dla TODO jest zerowy, mimo niezaliczonych asercji.

Test B14 z `waiting-order-fixture.py` sprawdza kolejność faktycznych potwierdzeń SMTP; skrypt odmawia pracy poza tymczasową bazą testu. Scenariusz pozostaje wykonywanym TODO do poprawki backendu, mimo że proces testowy kończy się kodem 0.

Dodatkowy test B23 odtwarza kolizję nazw różniących się wielkością polskich liter; pozostaje wykonywanym TODO do poprawki backendu. Test używa wyłącznie tymczasowej bazy i syntetycznych kont.
