(function () {
	function syncP2PNotice() {
		var notice = document.getElementById("p2p-privacy-notice");
		if (!notice) return;
		var stack = document.getElementById("provider-stack");
		var count = stack ? stack.querySelectorAll("[data-provider-card]").length : 0;
		var p2pToggle = document.getElementById("p2p_fallback");
		var p2pChecked = p2pToggle ? p2pToggle.checked : true;
		var show = count === 0 || p2pChecked;
		notice.classList.toggle("is-hidden", !show);
	}

	function syncProviderStack() {
		var stack = document.getElementById("provider-stack");
		if (!stack) {
			syncP2PNotice();
			return;
		}
		var cards = stack.querySelectorAll("[data-provider-card]");
		var active = new Set();
		cards.forEach(function (card, idx) {
			active.add(card.getAttribute("data-provider-card"));
			var badge = card.querySelector("[data-priority-badge]");
			if (badge) badge.textContent = "#" + (idx + 1);
			var upBtn = card.querySelector("[data-move-up]");
			if (upBtn) upBtn.disabled = idx === 0;
			var downBtn = card.querySelector("[data-move-down]");
			if (downBtn) downBtn.disabled = idx === cards.length - 1;
		});

		var select = document.getElementById("add-provider-select");
		var addBtn = document.getElementById("add-provider-btn");
		if (select && addBtn) {
			var firstAvailable = "";
			Array.from(select.options).forEach(function (opt) {
				var used = active.has(opt.value);
				opt.disabled = used;
				if (!used && !firstAvailable) firstAvailable = opt.value;
			});
			if (firstAvailable) {
				if (!select.value || active.has(select.value)) {
					select.value = firstAvailable;
				}
				addBtn.disabled = false;
			} else {
				addBtn.disabled = true;
			}
		}

		syncP2PNotice();
	}

	document.addEventListener("DOMContentLoaded", syncProviderStack);
	syncProviderStack();

	document.addEventListener("change", function (ev) {
		if (ev.target && ev.target.id === "p2p_fallback") {
			syncP2PNotice();
		}
	});

	document.addEventListener("click", function (ev) {
		var addBtn = ev.target.closest("#add-provider-btn");
		if (addBtn) {
			var select = document.getElementById("add-provider-select");
			var stack = document.getElementById("provider-stack");
			if (!select || !stack || !select.value) return;
			if (stack.querySelectorAll("[data-provider-card]").length >= 5) return;
			if (stack.querySelector('[data-provider-card="' + select.value + '"]')) return;
			var tpl = document.getElementById("provider-tpl-" + select.value);
			if (!tpl) return;
			var frag = tpl.content.cloneNode(true);
			var newCard = frag.querySelector("[data-provider-card]");
			stack.appendChild(frag);
			if (window.htmx && newCard) {
				window.htmx.process(newCard);
			}
			syncProviderStack();
			if (newCard) {
				var inp = newCard.querySelector('input[type="password"]');
				if (inp) inp.focus();
			}
			return;
		}

		var upBtn = ev.target.closest("[data-move-up]");
		if (upBtn) {
			var card = upBtn.closest("[data-provider-card]");
			if (card && card.previousElementSibling) {
				card.parentNode.insertBefore(card, card.previousElementSibling);
				syncProviderStack();
			}
			return;
		}

		var downBtn = ev.target.closest("[data-move-down]");
		if (downBtn) {
			var card = downBtn.closest("[data-provider-card]");
			if (card && card.nextElementSibling) {
				card.parentNode.insertBefore(card.nextElementSibling, card);
				syncProviderStack();
			}
			return;
		}

		var removeBtn = ev.target.closest("[data-remove-provider]");
		if (removeBtn) {
			var card = removeBtn.closest("[data-provider-card]");
			if (card) {
				card.remove();
				syncProviderStack();
			}
			return;
		}

		var toggleBtn = ev.target.closest("[data-toggle-password]");
		if (toggleBtn) {
			var inputId = toggleBtn.getAttribute("data-toggle-password");
			var input = document.getElementById(inputId);
			if (!input) return;
			var isHidden = input.type === "password";
			input.type = isHidden ? "text" : "password";
			toggleBtn.setAttribute("aria-pressed", isHidden ? "true" : "false");
			toggleBtn.setAttribute(
				"aria-label",
				isHidden ? "Hide secret value" : "Show secret value"
			);
			return;
		}

		var copyBtn = ev.target.closest("[data-copy-target]");
		if (copyBtn) {
			var selector = copyBtn.getAttribute("data-copy-target");
			var target = document.querySelector(selector);
			if (!target) return;
			var text = target.value || target.textContent || "";
			var label = copyBtn.querySelector("[data-copy-label]") || copyBtn;
			if (typeof copyBtn.dataset.copyOriginal === "undefined") {
				copyBtn.dataset.copyOriginal = label.textContent;
			}
			var original = copyBtn.dataset.copyOriginal;
			var markCopied = function () {
				if (copyBtn._copyTimer) {
					window.clearTimeout(copyBtn._copyTimer);
				}
				copyBtn.classList.add("is-copied");
				label.textContent = "Copied!";
				copyBtn._copyTimer = window.setTimeout(function () {
					copyBtn.classList.remove("is-copied");
					label.textContent = original;
					copyBtn._copyTimer = null;
				}, 1800);
			};
			var fallbackCopy = function () {
				if (typeof target.select === "function") {
					target.select();
					if (typeof target.setSelectionRange === "function") {
						target.setSelectionRange(0, text.length);
					}
					try {
						document.execCommand("copy");
					} catch (_) {}
				} else if (window.getSelection && document.createRange) {
					var sel = window.getSelection();
					var range = document.createRange();
					range.selectNodeContents(target);
					sel.removeAllRanges();
					sel.addRange(range);
					try {
						document.execCommand("copy");
					} catch (_) {}
					sel.removeAllRanges();
				}
				markCopied();
			};
			if (navigator.clipboard && navigator.clipboard.writeText) {
				navigator.clipboard.writeText(text).then(markCopied).catch(fallbackCopy);
			} else {
				fallbackCopy();
			}
		}
	});
})();
