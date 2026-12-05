// JavaScript sources of the built-in transform callbacks, exactly as
// `callback.toString()` yields them from the published
// @deepseek-ai/schemastery lib/index.mjs (tabs included); toJSON() emits them
// as the `callback` field.

package schemastery

const dateCallbackSource = "(value, options) => {\n\t\tconst date = new Date(value);\n\t\tif (isNaN(+date)) throw new ValidationError(`invalid date \"${value}\"`, options);\n\t\treturn date;\n\t}"

const regExpCallbackSource = "(value, options) => {\n\t\ttry {\n\t\t\treturn new RegExp(value, flag);\n\t\t} catch (e) {\n\t\t\tthrow new ValidationError(e.message, options);\n\t\t}\n\t}"

const arrayBufferSourceCallback = "(value, options) => {\n\t\t\tif (Binary.isSource(value)) return Binary.fromSource(value);\n\t\t\tthrow new ValidationError(`expected ArrayBufferSource but got ${value}`, options);\n\t\t}"

const arrayBufferEncodingCallback = "(value, options) => {\n\t\t\ttry {\n\t\t\t\treturn encoding === \"base64\" ? Binary.fromBase64(value) : Binary.fromHex(value);\n\t\t\t} catch (e) {\n\t\t\t\tthrow new ValidationError(e.message, options);\n\t\t\t}\n\t\t}"
