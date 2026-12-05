status: skip

# PARITY — third_party/element

DSH: `vendor/element` (`@deepseek-ai/cordis-element`). A message-element tree library (parse,
escape, `h()` builders, transform/render). Its only consumer in DSH is `vendor/im/element` (the IM
adapter stack), which is not part of any Host profile ZeoKeel ports. No Host package reached so far
imports it, so it is skipped; port it together with the IM stack if that is ever scheduled.
