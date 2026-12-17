/** 把字面量文案类型放宽为 string，供其他语言实现。 */
export type Widen<T> = { [K in keyof T]: T[K] extends string ? string : Widen<T[K]> }
