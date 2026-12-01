CXX ?= g++
CXXFLAGS ?= -O3 -std=c++17 -fPIC -fopenmp

UNAME_S := $(shell uname -s)
ifeq ($(UNAME_S),Darwin)
    LIBEXT := dylib
else
    LIBEXT := so
endif

all: libaether_cpuops.$(LIBEXT) bench_cpuops

libaether_cpuops.$(LIBEXT): aether_cpuops.cpp aether_cpuops.h
	$(CXX) $(CXXFLAGS) -shared -o $@ aether_cpuops.cpp

bench_cpuops: bench_cpuops.cpp libaether_cpuops.$(LIBEXT)
	$(CXX) $(CXXFLAGS) -Wl,-rpath,'$$ORIGIN' -o $@ bench_cpuops.cpp -L. -laether_cpuops

test: bench_cpuops
	./bench_cpuops

clean:
	rm -f libaether_cpuops.$(LIBEXT) bench_cpuops
