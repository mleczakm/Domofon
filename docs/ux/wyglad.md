# Wygląd, marka i wrażenia na telefonie

Gałąź `claude/branding` (na polecenie właściciela Claude przejął tu także pliki interfejsu).

## Zdjęcie i kolory wspólnoty
- Panel administratora → sekcja **Wygląd wspólnoty** (`#wyglad`): `POST /{t}/admin/wyglad` (pole `photo`, JPEG/PNG do 15 MB, krótszy bok ≥ 320 px), `POST …/wyglad/kolor` (`pick`), `POST …/wyglad/usun`. Wszystko działa bez JavaScriptu; z JS wybór koloru zapisuje się od razu, a wybrane zdjęcie widać przed wysłaniem.
- Serwer prostuje zdjęcie według EXIF, zmniejsza do 2000 i 720 px i zapisuje od nowa jako WebP — bez metadanych (lokalizacja, aparat). Oba rozmiary są w bazie (`tenant_covers`, migracja `009_blobs.sql`), zapisywane w jednej transakcji z paletą.
- Paleta (`internal/theme`): k-średnie w OKLab, do 5 kolorów; wybrany kolor daje komplet zmiennych CSS dla jasnego i ciemnego motywu z kontrastem WCAG AA (biały tekst na kolorze ≥ 4,6:1, kolor na tle ≥ 4,5:1). Zapis: `tenants.theme` (JSON), `tenants.cover_version` — migracja `008_branding.sql`.
- Zdjęcie: nagłówek listy spraw i strony powitalnej (`.cover-hero`) oraz rozmyte tło u góry każdej strony wspólnoty (`.backdrop`). Adres `/{t}/okladka/{wersja}-{rozmiar}.webp` jest publiczny jak strona powitalna i buforowany na rok.

## Marka, SEO, ikony
- Znak: dom jako dymek rozmowy, w gradiencie koloru wspólnoty. Ikony: `icon.svg`, `favicon-32.png`, `apple-touch-icon.png`, `icon-192/512.png`, `icon-maskable-512.png`, obraz podglądu linków `og.png` (1200×630).
- Indeksowane są tylko strona główna i polityka prywatności (canonical, opis, Open Graph, JSON-LD, `sitemap.xml`); strony wspólnot i kont mają `noindex`, a `robots.txt` blokuje resztę.
- Style i skrypty mają w adresie odcisk zawartości (`?v=`), więc po wdrożeniu przeglądarki pobierają je od razu, a poza tym trzymają rok.

## Telefon
- Dolny pasek nawigacji (Sprawy, Moje, +, Ustawienia, Panel/Wspólnoty) z bezpiecznymi marginesami iPhone’a; szklany nagłówek; sprężyste przyciski, stany wciśnięcia, pasek ładowania strony, wejścia kart i sekcji (wyłączane przez „ogranicz ruch”).
- Haptyka (`feel.js`): Android przez Vibration API, iPhone (iOS 18+) przez natywny przełącznik; wyłączenie: `localStorage['domofon:haptyka']='off'`.
- Bez przejść View Transitions i bez animacji całego `main`: w Chromium bez JS blokowały kliknięcia (testy U05/U25).

Testy: `internal/theme`, `TestCommunityPhotoGivesItsColoursAndBackground`, `TestPublicPagesAreReadyForSearchEngines`, Chromium „Wygląd: zdjęcie wspólnoty…”.

## Załączniki
- Przyjmowane (typ z zawartości, nie z nazwy): zdjęcia JPEG/PNG/WebP, PDF bez skryptów, DOCX/XLSX/PPTX i ODT/ODS/ODP bez makr, ActiveX i osadzonych obiektów, TXT i CSV (UTF-8, tylko pod własną nazwą). Odrzucane z komunikatem: makra, stare DOC/XLS/PPT i RTF, inne pliki. Te same zasady dotyczą plików z maili zarządcy.
- Zdjęcia są zmniejszane do 2048 px i zapisywane jako WebP (jakość 82) — także te wysyłane do zarządcy. Starsze programy pocztowe (np. Outlook 2016) mogą nie pokazać podglądu WebP, ale plik da się zapisać i otworzyć.
- Pliki są w bazie (`attachments.data`). Załączniki sprzed zmiany zostają w folderze plików i są czytane stamtąd; `domofon backup` kopiuje tylko je, resztę niesie kopia bazy; `restore-check` sprawdza sumy obu rodzajów.
- Biblioteka WebP: `github.com/gen2brain/webp` (libwebp przetłumaczony na czyste Go, bez CGO); obraz Dockera buduje się z `-tags nodynamic`, żeby nie sięgać po systemowe biblioteki.
