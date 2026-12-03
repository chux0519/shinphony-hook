cmake_minimum_required(VERSION 3.24)
project(screen_host_windows LANGUAGES CXX)

set(CMAKE_CXX_STANDARD 20)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_MSVC_RUNTIME_LIBRARY "MultiThreaded$<$<CONFIG:Debug>:Debug>")

if(MSVC)
  add_compile_options(/W4 /permissive- /utf-8 /EHsc)
  add_compile_definitions(WIN32_LEAN_AND_MEAN NOMINMAX UNICODE _UNICODE)
endif()

# Platform-independent pieces: built and tested everywhere.
add_library(screen_host_core STATIC
  src/nal.cpp
  src/video_math.cpp
)
target_include_directories(screen_host_core PUBLIC include)

enable_testing()
add_executable(screen_host_tests tests/test_main.cpp)
target_link_libraries(screen_host_tests PRIVATE screen_host_core)
add_test(NAME screen_host_tests COMMAND screen_host_tests)
