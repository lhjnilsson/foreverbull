"""Load every feature file under features/.

Step definitions are the plugins listed in tests/conftest.py.
"""

from pytest_bdd import scenarios


scenarios("features")
