export class Trend {
  constructor(name) {
    this.name = name;
    this.values = [];
    globalThis.__trends = globalThis.__trends || {};
    globalThis.__trends[name] = this;
  }
  add(v) {
    if (typeof v !== 'number' || Number.isNaN(v)) throw new Error(`Trend ${this.name} 的值不是数字：${v}`);
    this.values.push(v);
  }
}
export class Counter extends Trend {}
export class Rate extends Trend {}
