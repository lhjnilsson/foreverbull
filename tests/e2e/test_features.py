"""Load every feature file under tests/features/.

Step definitions are the plugins listed in tests/conftest.py.
The path is relative to this file. Nested feature directories are loaded.
"""

from pytest_bdd import scenarios


scenarios("../features")
