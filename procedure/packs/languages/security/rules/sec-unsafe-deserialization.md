# Untrusted bytes decoded into objects

A native deserializer lets the payload choose types and invoke methods.
`pickle`, Java `ObjectInputStream`, `yaml.load` with an unsafe loader,
`Marshal.load`, and PHP `unserialize` can run code when the bytes are
attacker-controlled.

## When to flag

- Python `pickle.loads`/`load`, `marshal.loads`, or `shelve.open` on bytes
  from a request, queue, cache, or writable file.
- Java `ObjectInputStream.readObject`, `XMLDecoder`, XStream/Kryo with
  arbitrary types, or Jackson polymorphic typing opened to arbitrary classes
  (`LaissezFaireSubTypeValidator`, `Id.CLASS`).
- Python `yaml.unsafe_load`, `yaml.full_load`, or `yaml.load` with
  `Loader=yaml.Loader`/`UnsafeLoader`/`FullLoader` (PyYAML 6 requires an
  explicit loader; `safe_load` is the safe form).
- Ruby `Marshal.load`, PHP `unserialize`, Node `node-serialize` or a
  `eval`-based deserializer, .NET `BinaryFormatter`/`LosFormatter` (the
  in-box `BinaryFormatter` throws from .NET 9).
- A deserializer configured to allow arbitrary classes, or a
  `readObject`/`readResolve` reachable from input that performs side effects.

## Do NOT flag

- JSON, protobuf, Avro, or MessagePack decoded into a fixed schema or DTO
  with no polymorphic type selection.
- `yaml.safe_load`, `ObjectInputFilter` allowlists, or a signed/encrypted
  payload whose integrity is verified before decoding.
- Code that only serializes; this rule is about decoding.
- A test fixture that round-trips a trusted object.
- A pickle the process writes and reads back where nothing else can write
  it; state that boundary, because only data that cannot have been tampered
  with is safe to unpickle.

## Evidence

Quote the deserializer and the byte source. Name the class or side effect
the attacker can reach.
