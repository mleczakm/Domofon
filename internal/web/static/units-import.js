(() => {
  'use strict';
  const section = document.querySelector('[data-units-import]');
  if (!section) return;
  const form = section.querySelector('[data-import-form]');
  const result = section.querySelector('[data-import-result]');
  const put = (parent, tag, value) => { const el = document.createElement(tag); el.textContent = value; parent.append(el); return el; };
  const post = async body => {
    const response = await fetch(section.dataset.unitsImport, {method: 'POST', headers: {'Accept': 'application/json'}, body});
    const data = await response.json();
    return {response, data};
  };
  let version = 0;
  form.hidden = false;
  const invalidate = () => { version++; result.replaceChildren(); };
  form.addEventListener('input', invalidate);
  form.addEventListener('change', invalidate);
  form.addEventListener('submit', async event => {
    event.preventDefault();
    const button = form.querySelector('button'); button.disabled = true;
    result.textContent = 'Sprawdzanie listy…';
    try {
      const body = new FormData(form);
      const currentVersion = version;
      const {response, data} = await post(body);
      if (currentVersion !== version) return;
      result.replaceChildren();
      if (!response.ok && !data.preview) { put(result, 'p', data.message || 'Nie udało się sprawdzić listy.'); return; }
      if (!response.ok) put(result, 'p', data.message || 'Lista wymaga poprawy.');
      const p = data.preview;
      put(result, 'p', `Do dodania: ${p.add.length}; bez zmian: ${p.unchanged}; do usunięcia: ${p.remove.length}.`);
      if (p.add.length) { const list = put(result, 'ul', ''); p.add.forEach(x => put(list, 'li', `Dodaj: ${x.unit}${x.label ? ' — ' + x.label : ''}`)); }
      if (p.remove.length) { const list = put(result, 'ul', ''); p.remove.forEach(x => put(list, 'li', `Usuń z listy: ${x.unit} (osób: ${x.members})`)); }
      if (p.errors.length) { const list = put(result, 'ul', ''); p.errors.forEach(x => put(list, 'li', `Wiersz ${x.line}: ${x.reason} (${x.text})`)); }
      if (!response.ok) return;
      const option = text => { const label = document.createElement('label'); label.className = 'check'; const input = document.createElement('input'); input.type = 'checkbox'; label.append(input); put(label, 'span', text); result.append(label); return input; };
      const skip = p.errors.length ? option('Świadomie pomijam błędne wiersze.') : null;
      const remove = data.removes_with_members ? option('Potwierdzam usunięcie z listy lokali, do których przypisano mieszkańców.') : null;
      const apply = put(result, 'button', 'Zatwierdź import'); apply.type = 'button'; apply.className = 'btn danger';
      apply.addEventListener('click', async () => {
        if (skip && !skip.checked || remove && !remove.checked) { put(result, 'p', 'Zaznacz wymagane decyzje albo popraw listę.'); return; }
        apply.disabled = true; body.set('confirm', '1'); if (skip) body.set('skip_errors', '1'); if (remove) body.set('remove_with_members', '1');
        try { const applied = await post(body); result.textContent = applied.response.ok ? 'Lista lokali została zapisana. Odśwież stronę, aby zobaczyć aktualne ustawienia.' : (applied.data.message || 'Nie udało się zapisać listy.'); }
        catch (_) { result.textContent = 'Nie udało się zapisać listy. Sprawdź stan przed ponowną próbą.'; }
      });
    } catch (_) { result.textContent = 'Nie udało się sprawdzić listy. Spróbuj ponownie.'; }
    finally { button.disabled = false; }
  });
})();
