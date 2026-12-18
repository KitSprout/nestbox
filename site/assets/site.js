// The copy buttons beside each command: copy the command, or select it when the clipboard cannot be used.
(() => {
  'use strict';

  const status = document.getElementById('copy-status');
  const copied = document.body.dataset.copied;
  const selected = document.body.dataset.selected;

  async function copyCommand(button) {
    const command = button.parentElement.querySelector('span');
    try {
      await navigator.clipboard.writeText(command.textContent);
      status.textContent = copied;
    } catch {
      const range = document.createRange();
      range.selectNodeContents(command);
      const selection = window.getSelection();
      selection.removeAllRanges();
      selection.addRange(range);
      status.textContent = selected;
    }
    button.title = status.textContent;
    button.classList.add('done');
    setTimeout(() => {
      button.classList.remove('done');
      button.removeAttribute('title');
    }, 1500);
  }

  // The buttons are hidden in the HTML, so that a page without scripts shows none that do nothing.
  document.querySelectorAll('.cmd button').forEach((button) => {
    button.addEventListener('click', () => copyCommand(button));
    button.hidden = false;
  });
})();
