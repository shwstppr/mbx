// Pages work without this. It follows logs, and keeps what is marked as live up to date.
{
  const live = () => document.querySelectorAll('[data-live]');

  const refresh = async () => {
    const response = await fetch(location.href, { headers: { Accept: 'text/html' } });
    if (!response.ok) return;
    const fresh = new DOMParser().parseFromString(await response.text(), 'text/html');
    for (const part of live()) {
      const next = fresh.getElementById(part.id);
      // Not while somebody uses it
      if (next && next.innerHTML !== part.innerHTML && !part.contains(document.activeElement)) part.innerHTML = next.innerHTML;
    }
  };

  const log = document.querySelector('pre[data-log]');
  const follow = async () => {
    const response = await fetch(log.dataset.log);
    const reader = response.body.pipeThrough(new TextDecoderStream()).getReader();
    log.textContent = '';
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      const atEnd = log.scrollHeight - log.scrollTop - log.clientHeight < 40;
      log.append(value);
      if (atEnd) log.scrollTop = log.scrollHeight;
    }
    if (log.dataset.running) await refresh();
  };
  if (log) follow().catch(() => log.append('\nThe connection was lost, reload the page to go on.\n'));

  if (live().length) {
    const again = async () => {
      if (!document.hidden) await refresh().catch(() => {});
      setTimeout(again, 5000);
    };
    setTimeout(again, 5000);
  }

  // Fields that depend on what is chosen in others. data-for has the values of the type,
  // and data-source the one of the source.
  const choices = { for: document.getElementById('type'), source: document.getElementById('source') };
  const show = () => {
    for (const field of document.querySelectorAll('[data-for], [data-source]')) {
      field.hidden = Object.entries(choices).some(([name, select]) =>
        select && field.dataset[name] && !field.dataset[name].split(' ').includes(select.value));
    }
  };
  for (const select of Object.values(choices)) select?.addEventListener('change', show);
  show();
}
