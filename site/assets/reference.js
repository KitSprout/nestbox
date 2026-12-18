// The filter of a reference page: show the entries whose name, kind, purpose, options, examples or messages hold every word typed.
(() => {
  'use strict';

  const box = document.querySelector('.filter');
  const input = document.getElementById('filter');
  const found = document.getElementById('found');
  const searched = 'h3 a, h3 .kind, .syn, .does, .opts, .ex > p, .cmd span';

  const entries = [...document.querySelectorAll('.entry')].map((entry) => ({
    entry,
    link: document.querySelector(`.index li a[href="#${entry.id}"]`).parentElement,
    // A translated page also finds an entry by the English words its translation stands for.
    text: [...entry.querySelectorAll(searched)].map((part) => part.textContent).concat(entry.dataset.also || '').join(' ').toLowerCase(),
  }));
  const groups = [...document.querySelectorAll('.group')].map((group) => ({
    group,
    link: document.querySelector(`.index .gn[href="#${group.id}"]`).parentElement,
  }));

  function filter() {
    const words = input.value.toLowerCase().split(/\s+/).filter(Boolean);
    let shown = 0;
    entries.forEach(({ entry, link, text }) => {
      const hit = words.every((word) => text.includes(word));
      entry.hidden = !hit;
      link.hidden = !hit;
      shown += hit ? 1 : 0;
    });
    groups.forEach(({ group, link }) => {
      const empty = !group.querySelector('.entry:not([hidden])');
      group.hidden = empty;
      link.hidden = empty;
    });
    document.querySelector('.how').hidden = words.length > 0;
    if (words.length === 0) found.textContent = '';
    else if (shown === 0) found.textContent = found.dataset.none;
    else found.textContent = found.dataset.some.replace('%n', shown).replace('%all', entries.length);
  }

  // A link to an entry the filter hides shows every entry again.
  function reveal() {
    const target = document.getElementById(decodeURIComponent(location.hash.slice(1)));
    if (!target || !target.closest('.group[hidden], .entry[hidden]')) return;
    input.value = '';
    filter();
    target.scrollIntoView();
  }

  // While typing far down the page, the first entry found comes into view.
  function typed() {
    filter();
    const first = entries.find(({ entry }) => !entry.hidden);
    if (input.value && first && first.entry.getBoundingClientRect().top < 0) first.entry.closest('.group').scrollIntoView();
  }

  input.addEventListener('input', typed);
  window.addEventListener('hashchange', reveal);
  box.hidden = false;
  if (input.value) filter(); // a value the browser kept on the way back
})();
