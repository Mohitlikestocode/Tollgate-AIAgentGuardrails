using Xunit;

namespace Tollgate.PolicyApi.Tests;

public class ComponentTests
{
    [Fact]
    public void NameIsSet() => Assert.False(string.IsNullOrEmpty(Tollgate.PolicyApi.Component.Name));
}
