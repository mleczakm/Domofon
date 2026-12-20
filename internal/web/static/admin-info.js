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
        if (params.has('from') && params.has('to') && params.get('from') > params.get('to')) {
          result.textContent = 'Data końcowa nie może być wcześniejsza od początkowej.'; return;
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
          const wizard = section.querySelector('[data-setup-wizard]');
          wizard.replaceChildren();
          const open = line(wizard, 'button', 'Przejdź przez kroki');
          open.type = 'button'; open.className = 'btn';
          const panel = line(wizard, 'div', ''); panel.className = 'notice'; panel.hidden = true;
          let index = 0;
          const destinations = {manager: '#setup-community', sender_domains: '#setup-community', units: '#setup-units', mail_test: '#setup-mail-test', invite: '#setup-invites', escalation: '#setup-community'};
          const render = focus => {
            const step = data.steps[index]; panel.replaceChildren();
            line(panel, 'p', `Krok ${index + 1} z ${data.steps.length} · ${step.done ? 'Gotowe' : 'Do zrobienia'} · ${step.required ? 'wymagane' : 'opcjonalne'}`);
            const heading = line(panel, 'h3', step.title); heading.tabIndex = -1;
            line(panel, 'p', step.hint);
            if (destinations[step.key]) {
              const link = line(panel, 'a', 'Przejdź do ustawienia'); link.href = destinations[step.key]; link.className = 'btn';
            }
            const controls = line(panel, 'div', ''); controls.className = 'row';
            const back = line(controls, 'button', 'Poprzedni krok'); back.type = 'button'; back.className = 'btn'; back.disabled = index === 0;
            back.addEventListener('click', () => { index--; render(true); });
            const next = line(controls, 'button', index === data.steps.length - 1 ? 'Zakończ przegląd' : 'Następny krok'); next.type = 'button'; next.className = 'btn';
            next.addEventListener('click', () => {
              if (index === data.steps.length - 1) { panel.hidden = true; open.focus(); return; }
              index++; render(true);
            });
            if (focus) heading.focus();
          };
          open.addEventListener('click', () => { index = Math.max(0, data.steps.findIndex(step => !step.done && step.required)); panel.hidden = false; render(true); });
        } else if (section.dataset.kind === 'statistics') {
          const m = data.metrics;
          line(result, 'p', `Sprawy wspólne: ${m.issues}. Sprawy prywatne nie są uwzględniane. Bez potwierdzonej wysyłki w pomiarach czasu: ${m.excluded.not_delivered}.`);
          const table = document.createElement('table');
          table.className = 't';
          const head = document.createElement('thead');
          const headerRow = document.createElement('tr');
          ['Miara', 'Liczba / mianownik', 'Mediana'].forEach(label => { const th = line(headerRow, 'th', label); th.scope = 'col'; });
          head.append(headerRow); table.append(head);
          const body = document.createElement('tbody');
          const addRow = (label, count, median) => { const row = document.createElement('tr'); const name = line(row, 'th', label); name.scope = 'row'; line(row, 'td', count); line(row, 'td', median); body.append(row); };
          const measure = (label, v) => addRow(label, v.suppressed ? 'Ukryta: zbyt mała grupa' : `${v.n} / ${v.denominator}`, v.suppressed ? 'Ukryta: zbyt mała grupa' : v.median_hours == null ? 'Brak danych' : `${v.median_hours.toLocaleString('pl-PL')} godz.`);
          measure('Pierwsza odpowiedź', m.first_reply);
          measure('Rozwiązanie', m.resolution);
          addRow(`Bez odpowiedzi po ${m.unanswered.threshold_days} dniach`, `${m.unanswered.n} / ${m.unanswered.denominator}`, '—');
          table.append(body); const wrapper = document.createElement('div'); wrapper.className = 'tablebox'; wrapper.append(table); result.append(wrapper);
          const categories = line(result, 'ul', '');
          m.categories.forEach(c => line(categories, 'li', c.suppressed ? `${c.category}: dane ukryte z powodu małej grupy` : `${c.category}: ${c.issues} spraw, powtarzające się: ${c.repeats}`));
          if (m.categories.some(category => category.suppressed) || m.first_reply.suppressed || m.resolution.suppressed) {
            line(result, 'p', 'Eksport CSV jest niedostępny dla tego okresu, ponieważ zawierałby liczebność małej grupy.');
          } else {
            params.set('format', 'csv');
            const link = line(result, 'a', 'Pobierz dane zagregowane (CSV)'); link.href = section.dataset.adminInfo + '?' + params;
          }
          if (params.has('from') && params.has('to')) {
            const from = new Date(params.get('from') + 'T00:00:00Z');
            const to = new Date(params.get('to') + 'T00:00:00Z');
            const day = 86400000;
            const length = Math.round((to - from) / day) + 1;
            const previousFrom = new Date(from.getTime() - length * day).toISOString().slice(0, 10);
            const previousTo = new Date(from.getTime() - day).toISOString().slice(0, 10);
            const comparison = line(result, 'section', '');
            line(comparison, 'h3', 'Porównanie z poprzednim okresem');
            line(comparison, 'p', `Poprzedni okres: ${previousFrom} – ${previousTo}. Oba okresy mają tyle samo dni kalendarzowych.`);
            const status = line(comparison, 'p', 'Pobieranie porównania…');
            try {
              const query = new URLSearchParams({from: previousFrom, to: previousTo});
              const previousResponse = await fetch(section.dataset.adminInfo + '?' + query, {headers: {'Accept': 'application/json'}});
              if (!previousResponse.ok) throw new Error('comparison failed');
              const previous = (await previousResponse.json()).metrics;
              status.remove();
              const comparisonTable = document.createElement('table'); comparisonTable.className = 't';
              const caption = document.createElement('caption'); caption.textContent = 'Mediana i liczebność próby: bieżący i poprzedni okres'; comparisonTable.append(caption);
              const head = document.createElement('thead'); const heading = document.createElement('tr');
              ['Miara', 'Bieżący okres', 'Poprzedni okres'].forEach(label => { const th = line(heading, 'th', label); th.scope = 'col'; });
              head.append(heading); comparisonTable.append(head);
              const tbody = document.createElement('tbody');
              const label = v => v.suppressed ? 'Ukryta: zbyt mała grupa' : v.median_hours == null ? `Brak danych (${v.n}/${v.denominator})` : `${v.median_hours.toLocaleString('pl-PL')} godz. (${v.n}/${v.denominator})`;
              [['Pierwsza odpowiedź', m.first_reply, previous.first_reply], ['Rozwiązanie', m.resolution, previous.resolution]].forEach(([name, current, old]) => {
                const row = document.createElement('tr'); const th = line(row, 'th', name); th.scope = 'row'; line(row, 'td', label(current)); line(row, 'td', label(old)); tbody.append(row);
              });
              comparisonTable.append(tbody); const box = document.createElement('div'); box.className = 'tablebox'; box.append(comparisonTable); comparison.append(box);
            } catch (_) { status.textContent = 'Nie udało się pobrać poprzedniego okresu.'; }
          } else {
            line(result, 'p', 'Aby porównać z poprzednim okresem, wybierz obie daty.');
          }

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
