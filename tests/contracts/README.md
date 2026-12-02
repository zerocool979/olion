# Contract validation

These scripts are source-controlled counterparts to the checks used while
authoring `contracts/`. They deliberately use only small, explicit dependencies
listed in `requirements.txt`.

From the repository root:

```bash
python -m pip install -r tests/contracts/requirements.txt
python tests/contracts/validate_contracts.py
python tests/contracts/check_routes.py
python tests/contracts/check_env.py
```

Each script accepts an optional repository-root argument, which is useful in CI
when the working directory differs. All scripts exit non-zero on failure.

`validate_contracts.py` checks YAML parsing, JSON Schema Draft 2020-12 metadata,
local event `$ref` resolution, and OpenAPI document validity. `check_routes.py`
compares gateway/Discussion route registrations with the OpenAPI paths;
`check_env.py` checks that config keys read by Go appear in `.env.example`.
