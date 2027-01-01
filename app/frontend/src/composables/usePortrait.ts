import { onMounted, onUnmounted, ref, watch, type Ref } from 'vue';

const SLEEP_AFTER = 90_000;

/** 仅欢迎页动态立绘订阅。指针用同一帧最后一个位置，不读草稿，也不驱动 Vue 按帧重绘。 */
export function usePortrait(root: Ref<HTMLElement | null>, animated: Ref<boolean>, scene: Ref<string>) {
  const sleeping = ref(false);
  const typing = ref(false);
  const blink = ref(false);
  const hidden = ref(document.hidden);
  const syncVisibility = () => { hidden.value = document.hidden; };
  onMounted(() => document.addEventListener('visibilitychange', syncVisibility));
  onUnmounted(() => document.removeEventListener('visibilitychange', syncVisibility));

  watch([root, animated, hidden, scene], ([el, enabled, paused, pose], _, cleanup) => {
    if (!el || !enabled || paused) return;
    let frame = 0, rest = 0, eyelids = 0, input = 0;
    let lastActivity = performance.now();
    let x = 0, y = 0;
    let hasPointer = false;
    const look = (dx: number, dy: number) => {
      el.style.setProperty('--look-x', `${dx * .56}%`);
      el.style.setProperty('--look-y', `${dy * .26}%`);
      el.style.setProperty('--lean', `${dx * 2.5}deg`);
    };
    const aim = () => {
      frame = 0;
      if (typing.value) return;
      const box = el.getBoundingClientRect();
      const dx = x - box.left - box.width * .5;
      const dy = y - box.top - box.height * .43;
      const dist = Math.max(135, Math.hypot(dx, dy));
      look(dx / dist, dy / dist);
    };
    // 不为每个 pointermove 重置计时器；到点只补剩余的时长。
    const checkRest = () => {
      const left = SLEEP_AFTER - (performance.now() - lastActivity);
      if (left > 0) rest = window.setTimeout(checkRest, left);
      else {
        sleeping.value = true;
        window.clearTimeout(eyelids);
        blink.value = false;
        look(0, 0);
      }
    };
    const startBlink = () => {
      if (pose !== 'welcome') return;
      eyelids = window.setTimeout(() => {
        blink.value = true;
        eyelids = window.setTimeout(() => { blink.value = false; startBlink(); }, 135);
      }, 2600 + Math.random() * 3800);
    };
    const wake = () => {
      lastActivity = performance.now();
      if (!sleeping.value) return;
      sleeping.value = false;
      startBlink();
      checkRest();
    };
    const point = (e: PointerEvent) => {
      wake();
      if (e.pointerType === 'touch') return;
      hasPointer = true;
      x = e.clientX;
      y = e.clientY;
      if (!typing.value && !frame) frame = requestAnimationFrame(aim);
    };
    const center = () => {
      hasPointer = false;
      cancelAnimationFrame(frame);
      frame = 0;
      look(0, 0);
    };
    const write = (e: Event) => {
      if (!(e.target instanceof HTMLTextAreaElement) || !el.closest('.welcome')?.contains(e.target)) return;
      wake();
      typing.value = true;
      look(-.45, 1);
      window.clearTimeout(input);
      input = window.setTimeout(() => {
        typing.value = false;
        if (hasPointer) aim();
        else center();
      }, 1050);
    };
    const controller = new AbortController();
    const options = { signal: controller.signal, passive: true, capture: true };
    window.addEventListener('pointermove', point, options);
    window.addEventListener('pointerdown', wake, options);
    window.addEventListener('keydown', wake, options);
    window.addEventListener('wheel', wake, options);
    window.addEventListener('input', write, options);
    window.addEventListener('blur', center, options);
    document.documentElement.addEventListener('pointerleave', center, { signal: controller.signal });
    startBlink();
    checkRest();
    cleanup(() => {
      controller.abort();
      center();
      for (const timer of [rest, eyelids, input]) window.clearTimeout(timer);
      typing.value = blink.value = sleeping.value = false;
    });
  }, { flush: 'post' });
  return { sleeping, typing, blink, hidden };
}
