(() => {
  'use strict';
  const line = (parent, tag, value) => {
    const item = document.createElement(tag);
    item.textContent = value;
    parent.append(item);
    return item;
  };
  document.querySelectorAll('[data-admin-info]').forEach(section => {
    const button = section.querySelector('[data-load]');
    const result = section.querySelector('[data-result]');
    button.hidden = false;
    button.addEventListener('click', async () => {
      button.disabled = true;
      result.textContent = 'Sprawdzanie…';
      try {
        const params = new URLSearchParams();
        if (section.dataset.kind === 'statistics') {
          if (section.querySelector('[data-from]').value) params.set('from', section.querySelector('[data-from]').value);
          if (section.querySelector('[data-to]').value) params.set('to', section.querySelector('[data-to]').value);
        }
        const endpoint = section.dataset.adminInfo + (params.size ? '?' + params : '');
        const response = await fetch(endpoint, {headers: {'Accept': 'application/json'}});
        if (!response.ok) throw new Error('request failed');
        const data = await response.json();
        result.replaceChildren();
        if (section.dataset.kind === 'setup') {
          line(result, 'p', data.ready ? 'Wspólnota jest gotowa do pracy.' : 'Przed uruchomieniem pozostały wymagane kroki.');
          const list = line(result, 'ul', '');
          data.steps.forEach(step => line(list, 'li', `${step.done ? 'Gotowe' : 'Do zrobienia'}: ${step.title}${step.required ? ' (wymagane)' : ' (opcjonalne)'}. ${step.hint}`));
        } else if (section.dataset.kind === 'statistics') {
          const m = data.metrics;
          line(result, 'p', `Sprawy wspólne: ${m.issues}. Pominięto prywatne: ${m.excluded.private}; bez potwierdzonej wysyłki w pomiarach czasu: ${m.excluded.not_delivered}.`);
          const table = document.createElement('table');
          table.className = 't';
          const head = document.createElement('thead');
          const headerRow = document.createElement('tr');
          ['Miara', 'Liczba / mianownik', 'Mediana'].forEach(label => { const th = line(headerRow, 'th', label); th.scope = 'col'; });
          head.append(headerRow); table.append(head);
          const body = document.createElement('tbody');
          const addRow = (label, count, median) => { const row = document.createElement('tr'); const name = line(row, 'th', label); name.scope = 'row'; line(row, 'td', count); line(row, 'td', median); body.append(row); };
          const measure = (label, v) => addRow(label, `${v.n} / ${v.denominator}`, v.suppressed ? 'Ukryta: zbyt mała grupa' : v.median_hours == null ? 'Brak danych' : `${v.median_hours.toLocaleString('pl-PL')} godz.`);
          measure('Pierwsza odpowiedź', m.first_reply);
          measure('Rozwiązanie', m.resolution);
          addRow(`Bez odpowiedzi po ${m.unanswered.threshold_days} dniach`, `${m.unanswered.n} / ${m.unanswered.denominator}`, '—');
          table.append(body); const wrapper = document.createElement('div'); wrapper.className = 'tablebox'; wrapper.append(table); result.append(wrapper);
          const categories = line(result, 'ul', '');
          m.categories.forEach(c => line(categories, 'li', `${c.category}: ${c.issues} spraw, powtarzające się: ${c.suppressed ? 'ukryte' : c.repeats}`));
          params.set('format', 'csv');
          const link = line(result, 'a', 'Pobierz dane zagregowane (CSV)'); link.href = section.dataset.adminInfo + '?' + params;
        } else {
          const list = line(result, 'ul', '');
          data.checks.forEach(check => line(list, 'li', `${check.ok ? 'OK' : 'Wymaga uwagi'}: ${check.detail}`));
          line(result, 'p', `Kolejka: oczekuje ${data.queue.pending}, ponawiane ${data.queue.retrying}, błędy ${data.queue.failed}, niepewne ${data.queue.unsure}.`);
          line(result, 'p', `Poczta dziś: ${data.mail.sent_today}; pozostały limit: ${data.mail.remaining == null ? 'brak danych lub limitu' : data.mail.remaining}.`);
          line(result, 'p', `Dane: baza ${data.data.db_bytes == null ? 'brak danych' : data.data.db_bytes + ' B'}, pliki ${data.data.files_bytes == null ? 'brak danych' : data.data.files_bytes + ' B'}.`);
          line(result, 'p', `Kopia: ${data.backup.last_at ? new Date(data.backup.last_at).toLocaleString('pl-PL', {timeZone: 'Europe/Warsaw'}) : 'brak danych'}.`);
          line(result, 'p', 'Jeśli kolejka stoi lub zadania kończą się błędem, skontaktuj się z operatorem. Brak danych o kopii wymaga sprawdzenia kopii u operatora.');
        }
      } catch (_) {
        result.textContent = 'Nie udało się pobrać danych. Spróbuj ponownie.';
      } finally {
        button.disabled = false;
      }
    });
  });
})();
