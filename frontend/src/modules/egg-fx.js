const moduleKeys = { scripts: 'workbench', ai: 'ai', vpn: 'vpn', host: 'host', memo: 'memo' };

export function eggFxState() {
  const timers = new Map();
  let heroTimer;

  return {
    moduleEggFx: { workbench: false, host: false, memo: false },
    moduleHeroEntering: '',
    moduleEggFxAI: false,
    moduleEggFxGeneration: 0,

    canAnimateModuleEggs() {
      return !this.rootDestroyed && !globalThis.document?.hidden &&
        !globalThis.window?.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
    },

    triggerModuleEggFx(key, durationMs) {
      if (key !== moduleKeys[this.tab] || !Object.prototype.hasOwnProperty.call(this.moduleEggFx, key) ||
          !this.canAnimateModuleEggs()) return;
      clearTimeout(timers.get(key));
      this.moduleEggFx[key] = true;
      timers.set(key, setTimeout(() => {
        timers.delete(key);
        this.moduleEggFx[key] = false;
      }, durationMs));
    },

    syncPromptEggFx(generating) {
      clearTimeout(timers.get('ai'));
      timers.delete('ai');
      this.moduleEggFxAI = generating && this.tab === 'ai' && this.canAnimateModuleEggs();
      if (!this.moduleEggFxAI) return;
      // The overview and compact heroes share one two-cycle window per request.
      timers.set('ai', setTimeout(() => {
        timers.delete('ai');
        this.moduleEggFxAI = false;
      }, 4000));
    },

    triggerModuleHeroEnter(tab) {
      if (!Object.prototype.hasOwnProperty.call(moduleKeys, tab) || !this.canAnimateModuleEggs()) return;
      clearTimeout(heroTimer);
      this.moduleHeroEntering = moduleKeys[tab];
      heroTimer = setTimeout(() => {
        heroTimer = undefined;
        this.moduleHeroEntering = '';
      }, 160);
    },

    clearModuleEggFx() {
      this.clearManualRunEggFx?.();
      for (const timer of timers.values()) clearTimeout(timer);
      timers.clear();
      clearTimeout(heroTimer);
      heroTimer = undefined;
      for (const key of Object.keys(this.moduleEggFx)) this.moduleEggFx[key] = false;
      this.moduleHeroEntering = '';
      this.moduleEggFxAI = false;
      // A successful reply from an earlier visit must not animate the current one.
      this.moduleEggFxGeneration++;
    },
  };
}
